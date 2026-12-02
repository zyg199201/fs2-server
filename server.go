package fs2server

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"net"
	"os"
	"sync"
	"time"

	"fs2server/proto"
)

// server.go —— 服务端主循环：监听 + 4 段握手状态机 + 上行分派。
//
// 唯一权威参考是 E:\封神2\fs2_emu_dev\tools\stub_login.py（8463 行），
// 它能把原版 fsrunner.exe 一路跑到战斗。握手四段逐段照抄 handle() 7477-7569：
//
//	hello        收两块 -> 回 128 字节垃圾（state1 验签必然失败，客户端 patch
//	             接管落 state=3）-> wait_verify，记 verify_deadline = now+2.0s
//	wait_verify  pop_frame 取 [4:len][payload]；pid==60 记 pending_verify，
//	             **其余 pid 全部塞进 carry**；到 deadline -> 发 chunk2 -> wait_pid2
//	wait_pid2    取一帧，**此时才建 RC4**（decode_uplink）-> established；
//	             先补发 verify_return(266) + version_return(3)，再重放 carry，
//	             最后处理当前帧
//	established  循环 pop_frame -> RC4 解密 -> 按 pid 分派
//
// 四条硬约束（stub_login.py 第 1-32 行）：
//	重要 1  必须先发 chunk2 才能把客户端从 state 3 推到 4
//	重要 2  RC4 只加密上行 payload，下行不加密；seed 恒为 0
//	重要 3  下行帧是 [4:pid][args...]，**绝不能再加 [4:len]**
//	重要 4  上行帧是 [4:len][pid][args...]，TCP 会粘包
//
// 还有一条不在文件头里的：**不要主动关连接**。handle() 的 finally
// （7575-7577）故意不 close —— 客户端会把这条连接复用进 login 阶段，
// 一旦 close，客户端 socket 触发 on_error，弹"友情提示/服务器连接失败"。
// Go 侧等价做法：handleConn 在 Read 返回错误后**不落 conn.Close()**，
// 直接 logout + return，让 GC 回收。

// Handler 是主循环分派表用的一等接口：一个 rpc fid 的处理函数。
//
// **为什么要在本包再定义一遍**：handlers 包已经有一个完全同形状的接口
// （handlers/team.go:25-27），但 handlers 反向 import 了 fs2server（拿
// World/PlayerActor），fs2server 若再 import handlers 就是循环依赖。
// 两个接口的方法集一模一样，handlers 包里 RegisterXxxHandlers 注册进去的
// 值因此天然满足这里这个接口，main.go 直接把那张表赋给 Server.Dispatch。
// **没有改 handlers/team.go**（红线：handlers/*.go 不许动）。
type Handler interface {
	Handle(a *PlayerActor, args []interface{})
}

// verifyGrace 是 wait_verify 的宽限时长。stub_login.py:62 的 VERIFY_GRACE = 2.0。
// 真实客户端在这 2 秒内把明文 verify(60) 发上来；回环测试则靠它触发 chunk2。
const verifyGrace = 2 * time.Second

// chunk2RandBytes 是 chunk2 明文里 seed 后面的随机段长度。stub_login.py:7468 的 60。
const chunk2RandBytes = 60

// keySeed 是 RC4 seed，**恒为 0**（stub_login.py:7469 `seed = 0`）。
// 注意 seed==0 不等于"未建立"：判定依据只能是 session.rc4 是否为 nil。
const keySeed uint32 = 0

// Server 是全局运行时。
type Server struct {
	Cfg      *ServerConfig
	World    *World
	RpcCfg   *proto.RpcConfig
	Auto     *proto.AutoResponder
	Teams    *TeamManager
	Votes    *VoteManager
	Trades   *TradeManager
	Stalls   *StallManager
	Dispatch map[int]Handler
	Players  map[uint32]*PlayerState // ScanPlayers 的产物

	// KeyPEM 是 embed/rsa_client_prikey.pem 的原始字节，
	// 握手 chunk2 用它推出的客户端公钥做 PKCS1v15 加密。
	KeyPEM []byte

	// Accounts 是宽松模式（LAX）下的账号表 ums -> *Account。
	Accounts map[string]*Account

	// DisableNPCPush 测试开关：关掉进图时的 NPC 推送，避免几百帧打乱帧序断言。
	// 生产恒为 false。
	DisableNPCPush bool

	// FinishDelay/RoundGaps 测试注入：StartFight 创建 BattleState 时带入
	//（收场演绎等待默认 4s；回合尾节奏缓冲默认 0.9s；324 等待兜底默认 8s；
	// <=0 用默认，测试注入短阈值避免真等）。
	FinishDelay  time.Duration
	TickGap      time.Duration
	DrawDoneWait time.Duration

	// logger 缺省时用标准 log（同时写 stdout 与 logs/server.log）。
	logger *log.Logger

	// sendMu 是本 server 的**下行发送锁**：它被传给本 server 的每一条
	// wireConn，因此同一 server 的所有下行 Write 全局串行。
	// 对齐 Python 参考实现的 send_lock（stub_login.py:7527 的
	// `self.send_lock = threading.Lock()`），见文件 wireConn 的说明。
	sendMu *sync.Mutex

	mu    sync.Mutex
	nextC int // 连接编号，只用于日志定位
}

// NewServer 建一个空的 Server，字段由调用方（main.go）按需填充。
func NewServer(cfg *ServerConfig) *Server {
	return &Server{
		Cfg:      cfg,
		Players:  map[uint32]*PlayerState{},
		Accounts: map[string]*Account{},
		logger:   log.Default(),
	}
}

// Logger 返回本服务用的 logger。
func (s *Server) Logger() *log.Logger { return s.logger }

// serverID 取配置里的 server_id；Cfg 为空时退回 stub_login.py:64 的 SERVER_ID。
// 登录链路在握手阶段就可能被调用（62/63 是明文包），必须不依赖 sess。
func (s *Server) serverID(sess *session) int32 {
	if s.Cfg != nil && s.Cfg.ServerID != 0 {
		return s.Cfg.ServerID
	}
	return defaultServerID
}

// Start 监听 Cfg.Addr + accept 循环，一连接一 goroutine。
// 对齐 stub_login.py:8504 main()：SO_REUSEADDR + listen(16)；端口被占直接返回错误。
func (s *Server) Start() error {
	addr := s.Cfg.Addr
	if addr == "" {
		addr = defaultServerAddr
	}
	l, err := net.Listen("tcp", addr)
	if err != nil {
		return fmt.Errorf("server: 监听 %s 失败（端口可能被占）: %w", addr, err)
	}
	return s.StartOn(l)
}

// StartOn 复用调用方已绑定的 listener 起 accept 循环（回环测试用 127.0.0.1:0 取随机端口）。
func (s *Server) StartOn(l net.Listener) error {
	s.logf("server: listening %s server_id=%d", l.Addr(), s.Cfg.ServerID)
	for {
		conn, err := l.Accept()
		if err != nil {
			s.logf("server: accept 失败: %v", err)
			continue
		}
		s.mu.Lock()
		s.nextC++
		cid := s.nextC
		s.mu.Unlock()
		go s.handleConn(cid, conn)
	}
}

// stage 是握手的 4 段状态机。
type stage int

const (
	stageHello       stage = iota // 等客户端的两块（签名块 + challenge）
	stageWaitVerify               // 已发 chunk1，等明文 verify，计时到宽限
	stageWaitPID2                 // 已发 chunk2，等第一帧（此时才建 RC4）
	stageEstablished              // 常态：每帧 RC4 解密后分派
)

func (st stage) String() string {
	switch st {
	case stageHello:
		return "hello"
	case stageWaitVerify:
		return "wait_verify"
	case stageWaitPID2:
		return "wait_pid2"
	case stageEstablished:
		return "established"
	}
	return "unknown"
}

// sendLock 返回本 server 的下行发送锁。
//
// 这里给一个懒初始化，是为了让"用字面量直接构造 Server"的旧测试代码也能安全下行
// （拿到的仍是同一把锁）。
func (s *Server) sendLock() *sync.Mutex {
	if s.sendMu == nil {
		s.mu.Lock()
		if s.sendMu == nil {
			s.sendMu = &sync.Mutex{}
		}
		m := s.sendMu
		s.mu.Unlock()
		return m
	}
	return s.sendMu
}

// wireConn 是一条连接的**下行包装器**：把 proto.EncodeChunk 与发送锁都下沉进
// 它的 Write，让"一帧下行"这件事只有一个出口。
//
// **为什么编码要下沉到 conn 包装器，而不是散在各调用点**：
// 下行帧有两条产生路径 —— 登录链路/握手的 sendPacket 直写，以及六个玩法模块的
// `a.Out <- pak.Bytes()`（handlers/*.go、scene.go、stall.go、trade.go）由
// actor.Run() 写出去。两条路径共用同一个 session，一旦有一处忘了 EncodeChunk，
// 客户端收到的就是**未编码的裸 FPacket**：下行协议硬约束是"一个 chunk 就是一个
// 完整包"（proto/wire.go 的 12 位符号流，重要 3），裸字节流解不出包，六个模块的
// 全部 S2C 帧作废。收口到 wireConn.Write 之后，两条路径必然同编码。
//
// **发送锁同理**：Python 参考实现里有 `self.send_lock = threading.Lock()`
// （stub_login.py:7527），注释原话"后台自动走动线程与主线程共用 socket"，
// 因为后台线程与握手主循环会同时写同一个 socket。Go 侧的等价物就是这里的 mu：
// 同一 server 的所有 wireConn 共用一把锁（由 Server 持有并传给每条 conn），
// 因此 actor.Run() 的 goroutine 与 handleConn 的 goroutine 不会把两帧写进同一条
// TCP 流里交错。
//
// **上行不经过它**：Read 原样代理给 inner，RC4 解密仍由 handleConn 自己做
// （重要 2：只加密上行 payload）。
type wireConn struct {
	inner net.Conn
	mu    *sync.Mutex
}

// Write 是**唯一**的下行出口：payload 先 EncodeChunk，再持锁写入 inner。
//
// 返回的 n 是**原始 payload 的长度**（不是编码后的 wire 长度），
// 调用方 `for { conn.Write(p) }` 的语义保持不变。
func (c *wireConn) Write(p []byte) (int, error) {
	wire := proto.EncodeChunk(p)
	mu := c.mu
	if mu == nil {
		mu = &sync.Mutex{}
	}
	mu.Lock()
	_, err := c.inner.Write(wire)
	mu.Unlock()
	if err != nil {
		return 0, err
	}
	return len(p), nil
}

// 其余方法原样代理给 inner。
func (c *wireConn) Read(b []byte) (int, error)         { return c.inner.Read(b) }
func (c *wireConn) Close() error                       { return c.inner.Close() }
func (c *wireConn) LocalAddr() net.Addr                { return c.inner.LocalAddr() }
func (c *wireConn) RemoteAddr() net.Addr               { return c.inner.RemoteAddr() }
func (c *wireConn) SetDeadline(t time.Time) error      { return c.inner.SetDeadline(t) }
func (c *wireConn) SetReadDeadline(t time.Time) error  { return c.inner.SetReadDeadline(t) }
func (c *wireConn) SetWriteDeadline(t time.Time) error { return c.inner.SetWriteDeadline(t) }

// 下面两个不在 net.Conn 接口里，是 TCPConn 的扩展方法。inner 通常就是 *net.TCPConn，
// 接口断言拿不到它，所以这里单声明一个 superset 接口再断言（不是 net.Conn 的断言，
// net.Conn 上没有这两个方法）。inner 不支持时返回错误，本服务从不走这条路径。
type relayConn interface {
	net.Conn
	ReadFrom(net.Addr) (int, net.Addr, error)
	WriteTo(net.Addr) (int, error)
}

func (c *wireConn) ReadFrom(r net.Addr) (int, net.Addr, error) {
	if rc, ok := c.inner.(relayConn); ok {
		return rc.ReadFrom(r)
	}
	return 0, nil, errors.New("wireConn: inner 不支持 ReadFrom")
}

func (c *wireConn) WriteTo(w net.Addr) (int, error) {
	if rc, ok := c.inner.(relayConn); ok {
		return rc.WriteTo(w)
	}
	return 0, errors.New("wireConn: inner 不支持 WriteTo")
}

// session 是一条连接的状态。字段名与 stub_login.py:7371 的 Session 一一对应。
type session struct {
	s             *Server
	conn          net.Conn
	wire          *wireConn // 下行包装器：EncodeChunk + 发送锁都在它里面
	cid           int
	buf           []byte
	stage         stage
	deadline      time.Time // wait_verify 的宽限截止
	rc4           *proto.RC4
	pendingVerify bool // wait_verify 阶段收到过 60，等 RC4 建立后补发 266+3
	verifyUIDs    int32
	carry         [][]byte // wait_verify 阶段收到的非 verify 包
	ums           string
	actor         *PlayerActor
	menuNPC       int32        // 当前点击的 NPC 实体 id（36 记、331 用）
	battle        *BattleState // 当前战斗状态（nil 表示不在战斗中）
	logoutOnce    sync.Once
}

// sendPacket 下行：payload 交给 sess.wire，由它 EncodeChunk 并持锁写入。
// **不加 [4:len] 外层长度**（重要 3）。
func (s *Server) sendPacket(sess *session, payload []byte) {
	writeDown(sess, func() (int, error) {
		return sess.wire.Write(payload)
	}, func(err error) {
		s.logf("conn %d: 写失败: %v", sess.cid, err)
	})
}

// sendRawChunk 是握手用的 sendPacket（stub_login.py:7436 send_raw_chunk 同名同义）。
func (s *Server) sendRawChunk(sess *session, payload []byte, tag string) {
	s.logf("conn %d: S->C %-20s wire=%dB", sess.cid, tag, len(proto.EncodeChunk(payload)))
	writeDown(sess, func() (int, error) {
		return sess.wire.Write(payload)
	}, func(err error) {
		s.logf("conn %d: 写 %s 失败: %v", sess.cid, tag, err)
	})
}

// writeDown 把"sess 可能为 nil / wire 可能未建"的判空收在一处，
// 然后调 fn 发帧；出错时调 onErr（nil 表示不打日志）。
func writeDown(sess *session, fn func() (int, error), onErr func(error)) {
	if sess == nil || sess.wire == nil {
		return
	}
	if _, err := fn(); err != nil && onErr != nil {
		onErr(err)
	}
}

// sendKeyChunk 发 chunk2：明文 = [u32 seed LE][60 字节随机]，用客户端公钥加密。
// 客户端用 CLIENT_PRIKEY 私钥解密后取明文前 4 字节作 RC4 seed。
// 照抄 stub_login.py:7495 的 send_key_chunk。
func (s *Server) sendKeyChunk(sess *session) error {
	chunk, err := proto.NewKeyChunk(keySeed, s.KeyPEM, chunk2RandBytes)
	if err != nil {
		return err
	}
	s.sendRawChunk(sess, chunk, "chunk2(rc4 key)")
	sess.rc4 = proto.NewRC4(keySeed)
	s.logf("conn %d: rc4 seed = 0x%08x", sess.cid, keySeed)
	return nil
}

// handleConn 是一条连接的 4 段状态机。
// **不在这里关连接**：Read 出错后只做 logout，把 socket 交给 GC（重要：不能主动 close）。
func (s *Server) handleConn(cid int, conn net.Conn) {
	sess := &session{
		s:    s,
		conn: conn,
		// 下行统一走 wireConn：EncodeChunk 与发送锁都在它的 Write 里。
		wire: &wireConn{inner: conn, mu: s.sendLock()},
		cid:  cid,
	}
	s.logf("conn %d: accepted %s", cid, conn.RemoteAddr())

	// state 0：必须先送 chunk0 = [4:len=8][8B 随机]，客户端拿它做 RSA priv_enc。
	// 照抄 handle() 7513 行。
	chunk0 := make([]byte, 12)
	binary.LittleEndian.PutUint32(chunk0, 8)
	if _, err := rand.Read(chunk0[4:]); err != nil {
		s.logf("conn %d: 生成 chunk0 随机段失败: %v", cid, err)
	}
	s.sendRawChunk(sess, chunk0, "chunk0")
	sess.stage = stageHello

	for {
		// 有缓冲就先处理：握手阶段每前进一次都会改 stage，
		// 已入 buf 的帧必须立刻消化，不能等下一次 Read。
		if len(sess.buf) > 0 {
			// 只有真正消化了数据才立刻再进状态机；半包则落到下面的 Read，
			// 否则 hello 第一块会让外层永远看不到第二块。
			if s.drain(sess) {
				continue
			}
		}
		data, err := s.readOnce(sess)
		if err != nil {
			s.logf("conn %d: 客户端断开/recv 错误: %v", cid, err)
			s.logout(sess)
			return
		}
		if len(data) == 0 {
			// 读到空 = 超时。宽限还没到就继续等；到了就发 chunk2 并进下一段。
			s.tickGrace(sess)
			continue
		}
		sess.buf = append(sess.buf, data...)
		s.logf("conn %d: C->S raw %dB (total %dB, stage=%s): %x",
			cid, len(data), len(sess.buf), sess.stage, data)
		s.drain(sess)
	}
}

// drain 按当前 stage 消化 sess.buf，直到 buf 空或该 stage 无事可做。
// 各 do* 只在自己这一段的语义内推进（doWaitVerify 到宽限就发 chunk2 转 wait_pid2，
// doWaitPID2 取走一帧后转 established），**不越段消费** —— 下一段由外层循环再进。
//
// 返回值表示"这一轮是否真正消化了数据"。半包（例如 hello 只到第一块）必须返回
// false，外层才能再 Read 取后续字节；否则 buf 永远非空，循环会空转等不到第二块。
func (s *Server) drain(sess *session) bool {
	switch sess.stage {
	case stageHello:
		return s.doHello(sess)
	case stageWaitVerify:
		return s.doWaitVerify(sess)
	case stageWaitPID2:
		return s.doWaitPID2(sess)
	case stageEstablished:
		return s.processFrames(sess)
	}
	return false
}

// tickGrace 是"这次 Read 空手"时的宽限检查：wait_verify 到点就发 chunk2 转 wait_pid2。
// 其余阶段空读没有可推进的事，直接返回。
func (s *Server) tickGrace(sess *session) {
	if sess.stage != stageWaitVerify {
		return
	}
	if time.Now().After(sess.deadline) {
		if err := s.sendKeyChunk(sess); err != nil {
			s.logf("conn %d: chunk2 失败: %v", sess.cid, err)
			return
		}
		sess.stage = stageWaitPID2
		s.logf("conn %d: verify 宽限到期，已发 chunk2", sess.cid)
	}
}

// readOnce 做一次有超时的 Read：
//   - stageHello 用 3 秒超时（等客户端发 hello）
//   - 其余阶段用 50ms：用来"排干已有数据后检查宽限是否到期"
//     （Python 侧是 settimeout(0.35) 的短超时无限期轮询，等价做法）
//
// 返回 (数据, 错误)。err == nil 且 len(data) == 0 表示**超时**（不是断开），
// 调用方必须继续等；err != nil 才是真断开。
func (s *Server) readOnce(sess *session) ([]byte, error) {
	timeout := 3 * time.Second
	if sess.stage != stageHello {
		timeout = 50 * time.Millisecond
	}
	_ = sess.conn.SetReadDeadline(time.Now().Add(timeout))
	tmp := make([]byte, 8192)
	n, err := sess.conn.Read(tmp)
	if n > 0 {
		return tmp[:n], nil
	}
	if err == nil {
		return nil, nil
	}
	if errors.Is(err, os.ErrDeadlineExceeded) || netErrTimeout(err) {
		return nil, nil
	}
	return nil, err
}

// netErrTimeout 判定 net.Error 的超时。
func netErrTimeout(err error) bool {
	var ne net.Error
	if errors.As(err, &ne) {
		return ne.Timeout()
	}
	return false
}

// doHello 等两块收齐：两块 `[4:len][block]`，合计 8 字节头之外至少 12 字节。
// 收齐后回 128 字节垃圾（state1 验签必然失败 -> 客户端 patch 接管 -> state=3）。
// 照抄 handle() 7534-7543。返回 true 表示已经消费掉两块。
func (s *Server) doHello(sess *session) bool {
	if len(sess.buf) < 12 {
		return false
	}
	blocks, _ := parseBlocks(sess.buf)
	// 消费边界只取**前两块**（hello 恰好两块：签名块 + challenge）。不能像
	// Python 参考实现那样 sum(blocks)：客户端把两块 hello 与明文 verify(60)
	// 粘在同一个 TCP 段发上来是合法且常见的，verify 帧的 [4:len] 前缀恰好
	// 满足块格式，会被 parseBlocks 贪婪数成第三块 —— 用全量 sum 会把消费
	// 边界推过 verify 帧头，重切片后只剩几字节碎片，popFrame 读 n<4 永远
	// 返回 nil，缓冲卡死、后续上行帧全部丢失。
	if len(blocks) < 2 || 8+blocks[0]+blocks[1] > len(sess.buf) {
		return false
	}
	s.logf("conn %d: hello blocks=%v", sess.cid, blocks)
	// 只消费两块本身，尾随字节留在 buf 里交给下一段状态机（外层 drain 会立即
	// 以 wait_verify 继续）。重切片推进起点、不原地左移，与 popFrame 的
	// 别名覆写陷阱（login.go pop_frame 注释）同一惯例。
	sess.buf = sess.buf[8+blocks[0]+blocks[1]:]
	s.sendRawChunk(sess, make([]byte, 128), "chunk1(garbage)")
	sess.stage = stageWaitVerify
	sess.deadline = time.Now().Add(verifyGrace)
	return true
}

// parseBlocks 数 buf 开头的 `[4:len][block]` 序列，返回 (各块长度, 长度之和)。
// 等价于 stub_login.py:122 的 parse_blocks。
func parseBlocks(buf []byte) ([]int, int) {
	var out []int
	total := 0
	pos := 0
	for pos+4 <= len(buf) {
		n := int(binary.LittleEndian.Uint32(buf[pos:]))
		if n > 4096 || pos+4+n > len(buf) {
			break
		}
		out = append(out, n)
		total += n
		pos += 4 + n
	}
	return out, total
}

// doWaitVerify 排干现有帧：pid==60 记 pending_verify，**其余 pid 全部塞进 carry**。
// 到宽限就发 chunk2 并转 wait_pid2。照抄 handle() 7546-7562。
// 返回 true 表示取走了完整帧，或宽限已推进到 wait_pid2。
func (s *Server) doWaitVerify(sess *session) bool {
	progress := false
	for {
		payload := popFrame(&sess.buf)
		if payload == nil {
			break
		}
		progress = true
		pid := uint32(binary.LittleEndian.Uint32(payload))
		s.logf("conn %d: wait_verify 帧 pid=%d len=%d", sess.cid, pid, len(payload))
		s.handleInbound(sess, pid, payload)
	}
	if time.Now().After(sess.deadline) {
		if err := s.sendKeyChunk(sess); err != nil {
			s.logf("conn %d: chunk2 失败: %v", sess.cid, err)
			return progress
		}
		sess.stage = stageWaitPID2
		s.logf("conn %d: verify 宽限到期，已发 chunk2", sess.cid)
		return true
	}
	return progress
}

// doWaitPID2 取一帧，**此时才建 RC4**，然后进 established。
// 照抄 handle() 7565-7584：补发 266+3 -> 重放 carry -> 处理当前帧。
func (s *Server) doWaitPID2(sess *session) bool {
	payload := popFrame(&sess.buf)
	if payload == nil {
		return false
	}
	dec := proto.UplinkDecrypt(sess.rc4, payload)
	pid := uint32(binary.LittleEndian.Uint32(dec))
	sess.stage = stageEstablished
	s.logf("conn %d: *** RC4 已建立，首帧 pid=%d len=%d", sess.cid, pid, len(dec))

	if sess.pendingVerify {
		s.sendPacket(sess, BuildVerifyReturn(s.Cfg.ServerID, sess.verifyUIDs, 0, ""))
		s.sendPacket(sess, BuildVersionReturn(0, "UTF-8"))
		sess.pendingVerify = false
	}
	for _, p := range sess.carry {
		pid2 := uint32(binary.LittleEndian.Uint32(p))
		s.handleRPC(sess, pid2, p)
	}
	sess.carry = nil
	s.handleRPC(sess, pid, dec)
	return true
}

// processFrames established 常态：循环取帧 -> RC4 解密 -> 分派。
// 照抄 handle() 7587-7597。返回 true 表示取走过至少一帧。
func (s *Server) processFrames(sess *session) bool {
	progress := false
	for {
		payload := popFrame(&sess.buf)
		if payload == nil {
			break
		}
		progress = true
		dec := proto.UplinkDecrypt(sess.rc4, payload)
		pid := uint32(binary.LittleEndian.Uint32(dec))
		s.logf("conn %d: packet pid=%d len=%d: %x", sess.cid, pid, len(dec), dec)
		s.handleRPC(sess, pid, dec)
	}
	return progress
}

// handleInbound 是 wait_verify 阶段的逐帧处理：
// pid==60 记 pending_verify，其余进 carry（此时 RC4 未建立，全部是明文）。
func (s *Server) handleInbound(sess *session, pid uint32, payload []byte) {
	if pid == uint32(pidVerify) {
		ums, pos := readStrLE(payload, 4)
		pwd, pos := readStrLE(payload, pos)
		utype := readI32(payload, pos)
		s.ensureAccount(sess, ums, pwd, utype)
		sess.verifyUIDs = int32(len(s.UIDsForUMS(sess.ums)))
		sess.pendingVerify = true
		return
	}
	s.logf("conn %d: carry pid=%d 进 established", sess.cid, pid)
	sess.carry = append(sess.carry, payload)
}

// handleRPC 是一个已解密的 pid+payload 的分派入口。
//
// 优先级（照 stub_login.py:8494 handle_rpc 的 else 语义）：
//  1. 登录链路 8 条 pid（2/60/62/63/64/66/71/80）——应答是手拼帧
//  2. 没有 actor（RC4 建立前的 62/63 明文包）-> 兜底应答
//  3. actor.Dispatch 命中 -> 投递进 actor goroutine（在 actor 自己的 goroutine 里跑，
//     避免跨 goroutine 读别人的 State）
//  4. 都没有 -> 兜底零值应答（有同名 rpc_client_* 才发）
//  5. 连兜底都没有 -> 打日志、**不回包**
func (s *Server) handleRPC(sess *session, pid uint32, dec []byte) {
	if sess == nil || len(dec) < 4 {
		return
	}
	pid = uint32(binary.LittleEndian.Uint32(dec))
	if s.handleLogin(sess, pid, dec) {
		return
	}

	// 登录链路之外才有 actor；没登录就没有 Dispatch（62/63 在 carry 重放时已带 actor）
	if sess.actor == nil {
		if s.Auto != nil {
			if pkt, ok := s.Auto.BuildEmptyForServer(int(pid)); ok {
				s.sendPacket(sess, pkt)
				return
			}
		}
		s.logf("conn %d: 未登录帧 pid=%d（无 actor）", sess.cid, pid)
		return
	}
	// 注意：**不要**在这里排空 actor.Out。Out 现在只有一个消费者 —— actor.Run()，
	// 它把帧经 a.Conn（即 wireConn）写出。曾经这里还有一个 flushOut 消费者，
	// 与 Run() 抢同一个 channel（竞态取帧），且它对取到的帧重新 EncodeChunk，
	// 而 Run() 原样写裸字节：两条路必有一路发出未编码的 FPacket。
	h := s.Dispatch[int(pid)]
	if h != nil {
		pak, err := proto.ParseFPacket(dec)
		if err != nil {
			s.logf("conn %d: parse pid=%d 失败: %v", sess.cid, pid, err)
			return
		}
		args, err := proto.UnpackCall(s.RpcCfg, int(pid), pak)
		if err != nil {
			s.logf("conn %d: unpack pid=%d 失败: %v", sess.cid, pid, err)
			return
		}
		m := DispatchMsg{H: h, Args: args}
		select {
		case sess.actor.In <- m:
		default:
			s.logf("conn %d: actor In 满，丢 pid=%d", sess.cid, pid)
		}
		return
	}

	if s.Auto != nil {
		if pkt, ok := s.Auto.BuildEmptyForServer(int(pid)); ok {
			s.sendPacket(sess, pkt)
			s.logf("conn %d: pid=%d 兜底零值应答", sess.cid, pid)
			return
		}
	}
	s.logf("conn %d: unhandled pid=%d (no client counterpart)", sess.cid, pid)
}

// DispatchMsg 把一次 handler 调用包成 Msg，投递进 actor 的 In。
// 这样 handler 跑在**该玩家自己的 goroutine** 里，可以安全读/写 State，
// 不必额外加锁（见 actor.go 文件头的约定）。
type DispatchMsg struct {
	H    Handler
	Args []interface{}
}

func (m DispatchMsg) Apply(st *PlayerState, a *PlayerActor) {
	if m.H == nil || a == nil {
		return
	}
	var args []interface{}
	if len(m.Args) > 0 {
		args, _ = m.Args[0].([]interface{})
	}
	m.H.Handle(a, args)
}

func (s *Server) logf(format string, args ...interface{}) {
	if s.logger != nil {
		s.logger.Printf(format, args...)
	}
}
