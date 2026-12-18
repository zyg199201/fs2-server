package loadtest

import (
	"encoding/binary"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"sync"
	"time"

	"fs2server"
	"fs2server/internal/protocol"
)

// fake_client.go —— 压测用的假客户端。
//
// **必须走真实 wire 层**。计划文档的版本裸写 `pak.Bytes()`，连 EncodeChunk 都没有，
// 而服务端（server.go 的 handleConn）只认 12 位符号流 chunk，裸字节一个都连不上 →
// 压测结果全是 0、假绿。本文件照抄 test/server_test.go 的客户端逻辑，那份代码已经
// 踩过全部坑（半包、粘包、RC4 跨帧保留、266+3 补发时机）。
//
// 协议硬约束（stub_login.py 第 1-32 行）：
//
//	上行 = EncodeChunk([4:len][ pid+args 过 RC4 ])，长度前缀 + RC4
//	下行 = DecodeChunk 逐 chunk 解，开头是 pid，没有长度前缀
//	RC4 只加密上行，seed 恒为 0
//
// 每个假客户端走完整登录链路：握手 → 明文 verify(60) → 收 chunk2 建 RC4 →
// 62/63/64（收 270→28→284→290→17→300）。这样才真正压到 spawnActor + World.Register
// + JoinScene + 进图三连，而不是只压握手。

// 下行帧要解出的 pid。
const (
	pidResponseLoginKey = 264
	pidVerifyReturn     = 266
	pidVersionReturn    = 3
	pidUseLoginKeyRet   = 275
	pidUIDList          = 273
	pidLoginReturn      = 270
	pidEnterScene       = 28
	pidHeroProp         = 284
	pidPlayerDetail     = 290
	pidAddPlayer        = 17
	pidLoginFinish      = 300
)

// le32 小端 uint32。
func le32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// leStrLE 是 [u32 长度][字节]。
func leStrLE(s string) []byte {
	b := []byte(s)
	return append(le32(uint32(len(b))), b...)
}

// uplinkFrame 拼一个上行帧：[4:len][payload]（重要 4）。
func uplinkFrame(payload []byte) []byte {
	return append(le32(uint32(len(payload))), payload...)
}

// FakeClient 是一个假客户端。
//
// rc4 与 buf 都必须跨帧保留（test/server_test.go:67 的 testConn 同款）：
//
//   - rc4：chunk2 之后同一条连接共用一套 RC4 状态，每发一个上行帧都要继续推进；
//   - buf：一次 Read 可能带回多个下行 chunk，DecodeChunk 只取第一个，其余留给下次。
type FakeClient struct {
	ID  int
	UMS string
	UID uint32

	conn net.Conn
	rc4  *proto.RC4
	buf  []byte

	rtts []float64 // 单位 ms；Run 返回后只读

	Pings    int64
	Replies  int64
	Lost     int64
	FailPing int64 // ping 阶段超时次数
	Broken   int64 // 连接中途被断
}

// NewFakeClient 建一个假客户端（UMS/UID 用于完整登录链路）。
func NewFakeClient(id int, ums string, uid uint32) *FakeClient {
	return &FakeClient{ID: id, UMS: ums, UID: uid}
}

// encryptFrame 是 chunk2 之后的常态上行帧：payload 先过本连接的 RC4 再包长度前缀。
// 每次调用都推进 RC4 状态（流式），必须按顺序发。
func (f *FakeClient) encryptFrame(payload []byte) []byte {
	return uplinkFrame(f.rc4.Transform(payload))
}

// readChunk 收一个下行 chunk 并解码。返回 (payload, wire 原始字节, error)。
// 半包（proto.ErrWireIncomplete）时继续 Read，一个字节都不能吞。
func (f *FakeClient) readChunk(deadline time.Duration) ([]byte, []byte, error) {
	_ = f.conn.SetReadDeadline(time.Now().Add(deadline))
	tmp := make([]byte, 8192)
	for {
		if len(f.buf) > 0 {
			plain, consumed, err := proto.DecodeChunkErr(f.buf)
			switch {
			case err == nil:
				wire := append([]byte(nil), f.buf[:consumed]...)
				f.buf = append(f.buf[:0], f.buf[consumed:]...)
				return plain, wire, nil
			case err == proto.ErrWireIncomplete:
				// 半包，继续读
			default:
				return nil, nil, err
			}
		}
		n, err := f.conn.Read(tmp)
		if n > 0 {
			f.buf = append(f.buf, tmp[:n]...)
			continue
		}
		if err != nil {
			return nil, nil, err
		}
	}
}

// chunkPID 取下行帧开头那个 u32。
func chunkPID(plain []byte) uint32 {
	if len(plain) < 4 {
		return ^uint32(0)
	}
	return binary.LittleEndian.Uint32(plain)
}

// 错误分类哨兵（供 Run 的调用方分类计数）。
type errKind int

const (
	kindDial  errKind = iota // TCP 连不上
	kindHand                 // 握手卡住 / 收不到 chunk
	kindLogin                // 登录链路应答不对或超时
	kindNone
)

type stepErr struct {
	kind errKind
	msg  string
}

func (e *stepErr) Error() string { return e.msg }

func fail(k errKind, format string, a ...interface{}) error {
	return &stepErr{kind: k, msg: fmt.Sprintf(format, a...)}
}

// Kind 把一个 error 归类。
func Kind(err error) errKind {
	if se, ok := err.(*stepErr); ok {
		return se.kind
	}
	return kindHand // 未知（readChunk 的超时/EOF）保守归到握手类
}

// Run 走完握手 + 完整登录链路，然后进入 ping 循环直到 stop 被关闭或 duration 到。
//
// 返回 nil 表示成功进到 ping 阶段；非 nil 用 Kind(err) 分类。
func (f *FakeClient) Run(addr string, duration time.Duration, stop <-chan struct{}) error {
	// ① TCP 连接
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		return fail(kindDial, "dial: %v", err)
	}
	f.conn = conn
	defer conn.Close()

	// ② 握手四段
	if err := f.handshake(); err != nil {
		return err
	}

	// ③ 完整登录链路
	if err := f.loginChain(); err != nil {
		return err
	}

	// ④ ping 循环
	f.pingLoop(duration, stop)
	return nil
}

// handshake 走握手四段。成功时本连接的 rc4 已建立（seed=0）。
func (f *FakeClient) handshake() error {
	const t = 6 * time.Second

	// ① 收 chunk0 = [4:len=8][8B 随机]
	chunk0, _, err := f.readChunk(t)
	if err != nil {
		return fail(kindHand, "收 chunk0: %v", err)
	}
	if len(chunk0) != 12 || binary.LittleEndian.Uint32(chunk0) != 8 {
		return fail(kindHand, "chunk0 len=%d，期望 12", len(chunk0))
	}

	// ② 回两块：[4:128][128B] + [4:8][8B]
	if _, err := f.conn.Write(append(le32(128), make([]byte, 128)...)); err != nil {
		return fail(kindHand, "写 block1: %v", err)
	}
	if _, err := f.conn.Write(append(le32(8), make([]byte, 8)...)); err != nil {
		return fail(kindHand, "写 block2: %v", err)
	}

	// ③ 收 chunk1 = 128 字节垃圾
	chunk1, _, err := f.readChunk(t)
	if err != nil {
		return fail(kindHand, "收 chunk1: %v", err)
	}
	if len(chunk1) != 128 {
		return fail(kindHand, "chunk1 len=%d，期望 128", len(chunk1))
	}

	// ④ 发明文 verify(60)：[pid=60][str ums][str passwd][i32 ums_type]
	verify := append(le32(60), leStrLE(f.UMS)...)
	verify = append(verify, leStrLE("pwd")...)
	verify = append(verify, le32(1)...)
	if _, err := f.conn.Write(uplinkFrame(verify)); err != nil {
		return fail(kindHand, "写 verify: %v", err)
	}

	// ⑤ 等 2s 宽限 → 收 chunk2（RSA 密文 128 字节）。到达即表示服务端已 NewRC4(0)。
	//    6s 含 2s 宽限 + 余量。
	chunk2, _, err := f.readChunk(t)
	if err != nil {
		return fail(kindHand, "收 chunk2: %v", err)
	}
	if len(chunk2) != 128 {
		return fail(kindHand, "chunk2 len=%d，期望 128", len(chunk2))
	}
	f.rc4 = proto.NewRC4(0)
	return nil
}

// consumeDeferredReply 吃掉"首帧 RC4 建立"时补发的 266 + 3。
//
// stub_login.py:7715-7720：先补 verify_return(266) 与 version_return(3)，再重放 carry，
// 最后处理当前帧。因此它必须在写第一个加密帧之后调（266+3 是 doWaitPID2 里"首个加密帧
// 到达"时才补发的），否则会读超时 6 秒。
func (f *FakeClient) consumeDeferredReply() error {
	const t = 6 * time.Second
	p, _, err := f.readChunk(t)
	if err != nil {
		return fail(kindLogin, "等补发 266: %v", err)
	}
	if chunkPID(p) != pidVerifyReturn {
		return fail(kindLogin, "补发第 1 帧不是 266 而是 %d", chunkPID(p))
	}
	p, _, err = f.readChunk(t)
	if err != nil {
		return fail(kindLogin, "等补发 3: %v", err)
	}
	if chunkPID(p) != pidVersionReturn {
		return fail(kindLogin, "补发第 2 帧不是 3 而是 %d", chunkPID(p))
	}
	return nil
}

// loginChain 走 62 → 63 → 64 完整登录。
func (f *FakeClient) loginChain() error {
	const t = 8 * time.Second

	// 62 request_login_key -> 264。host_id 原样回显（login.go:282）。
	hostID := uint32(104001)
	if _, err := f.conn.Write(f.encryptFrame(append(le32(62), le32(hostID)...))); err != nil {
		return fail(kindLogin, "写 62: %v", err)
	}
	if err := f.consumeDeferredReply(); err != nil {
		return err
	}
	p, _, err := f.readChunk(t)
	if err != nil {
		return fail(kindLogin, "等 264: %v", err)
	}
	if chunkPID(p) != pidResponseLoginKey {
		return fail(kindLogin, "62 应答不是 264 而是 %d", chunkPID(p))
	}

	// 63 use_login_key -> 275 + 273(uid_list)
	if _, err := f.conn.Write(f.encryptFrame(le32(63))); err != nil {
		return fail(kindLogin, "写 63: %v", err)
	}
	for _, want := range []uint32{pidUseLoginKeyRet, pidUIDList} {
		p, _, err = f.readChunk(t)
		if err != nil {
			return fail(kindLogin, "等 63 应答 %d: %v", want, err)
		}
		if chunkPID(p) != want {
			return fail(kindLogin, "63 应答期望 %d 收到 %d", want, chunkPID(p))
		}
	}

	// 64 login -> 依次 270 / 28 / 284 / 290 / 17 / 300
	// login.go:424 的 sendEnterGame 有 600ms sleep（284/290 之后、17 之前），链路非瞬间。
	if _, err := f.conn.Write(f.encryptFrame(append(le32(64), le32(f.UID)...))); err != nil {
		return fail(kindLogin, "写 64: %v", err)
	}
	want := []uint32{pidLoginReturn, pidEnterScene, pidHeroProp,
		pidPlayerDetail, pidAddPlayer, pidLoginFinish}
	for _, w := range want {
		p, _, err = f.readChunk(t)
		if err != nil {
			return fail(kindLogin, "等 64 应答 %d: %v", w, err)
		}
		if chunkPID(p) != w {
			return fail(kindLogin, "64 应答期望 %d 收到 %d", w, chunkPID(p))
		}
	}
	return nil
}

// pingLoop 每 interval 发一个 62 ping，量收到 264 的 RTT。
// 同步读（每个 ping 后等它的 264），不另起 goroutine——假客户端不收服务端主动推的其他帧。
func (f *FakeClient) pingLoop(duration time.Duration, stop <-chan struct{}) {
	const (
		interval   = 100 * time.Millisecond
		rttTimeout = 3 * time.Second
	)
	deadline := time.Now().Add(duration)
	for {
		select {
		case <-stop:
			return
		default:
		}
		if time.Now().After(deadline) {
			return
		}

		start := time.Now()
		if _, err := f.conn.Write(f.encryptFrame(append(le32(62), le32(104001)...))); err != nil {
			f.Broken++
			return
		}
		p, _, err := f.readChunk(rttTimeout)
		if err != nil {
			if nerr, ok := err.(net.Error); ok && nerr.Timeout() {
				f.Lost++
				f.FailPing++
				continue
			}
			f.Broken++
			return
		}
		if chunkPID(p) != pidResponseLoginKey {
			continue // 服务端推广播等无关帧，不算 RTT
		}
		rttMs := float64(time.Since(start).Nanoseconds()) / 1e6
		f.rtts = append(f.rtts, rttMs)
		f.Pings++
		f.Replies++

		if rest := interval - time.Since(start); rest > 0 {
			select {
			case <-time.After(rest):
			case <-stop:
				return
			}
		}
	}
}

// PreparePlayers 在 workDir 的 players 子目录里生成 n 份存档，uid 从 100001 起。
// 每份的 UMS 与 UID 对应同一个账号（UMS = umsPrefix + 序号），这样每个假客户端用
// 各自那份的 ums/uid，不会串号（UIDsForUMS 按 ums 过滤）。
// 返回 playersDir 与 (ums, uid) 列表。不改 storage.go（红线）。
func PreparePlayers(workDir, umsPrefix string, n int) (string, [][2]string, error) {
	playersDir := filepath.Join(workDir, "players")
	if err := os.MkdirAll(playersDir, 0o755); err != nil {
		return "", nil, err
	}
	accounts := make([][2]string, 0, n)
	for i := 0; i < n; i++ {
		uid := uint32(100001 + i)
		ums := fmt.Sprintf("%s%03d", umsPrefix, i)
		st := &fs2server.PlayerState{
			UID:     uid,
			UMS:     ums,
			Name:    fmt.Sprintf("压测%03d", i),
			Icon:    10001,
			Level:   30,
			JIngjie: 2,
			School:  1,
			Title:   "压测称号",
			Faction: "镇国府",
		}
		if err := fs2server.SavePlayer(playersDir, uid, st); err != nil {
			return "", nil, fmt.Errorf("SavePlayer uid=%d: %w", uid, err)
		}
		accounts = append(accounts, [2]string{ums, fmt.Sprintf("%d", uid)})
	}
	return playersDir, accounts, nil
}

// Report 是一轮压测的汇总统计。
type Report struct {
	Total     int   // 假客户端总数
	Connected int   // 完成握手 + 登录 + 进图的成功数
	Pings     int64 // 发出的上行 ping 帧总数
	Replies   int64 // 收到的下行帧总数
	Lost      int64 // 超时未收到 264 的 ping 数

	FailDial   int // TCP 连不上
	FailHand   int // 握手卡住 / 收不到 chunk
	FailLogin  int // 登录链路应答不对或超时
	FailPingTO int // 登录成功但 ping 阶段超时
	Disconnect int // 压测中途被服务端断开

	RTTP99Ms float64
	RTTMaxMs float64

	mu     sync.Mutex
	rttAll []float64
}

// Collect 把一个客户端的计数与 RTT 累加进 Report（在 Run 返回之后调，无并发写）。
func (f *FakeClient) Collect(r *Report) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Pings += f.Pings
	r.Replies += f.Replies
	r.Lost += f.Lost
	r.FailPingTO += int(f.FailPing)
	r.Disconnect += int(f.Broken)
	r.rttAll = append(r.rttAll, f.rtts...)
}

// Finish 算 P99 / Max RTT（所有客户端 Collect 完之后调）。
func (r *Report) Finish() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.rttAll) == 0 {
		return
	}
	sort.Float64s(r.rttAll)
	idx := int(float64(len(r.rttAll)-1) * 0.99)
	if idx < 0 {
		idx = 0
	}
	r.RTTP99Ms = r.rttAll[idx]
	r.RTTMaxMs = r.rttAll[len(r.rttAll)-1]
}

// RunMany 起一个假客户端并在它返回后统计成败。
// 这是压测主循环里的单客户端逻辑，供 cmd/fakeloader 的并发调度调用。
func RunMany(c *FakeClient, addr string, duration time.Duration, stop <-chan struct{}, r *Report) {
	err := c.Run(addr, duration, stop)
	if err != nil {
		switch Kind(err) {
		case kindDial:
			r.mu.Lock()
			r.FailDial++
			r.mu.Unlock()
		case kindHand:
			r.mu.Lock()
			r.FailHand++
			r.mu.Unlock()
		case kindLogin:
			r.mu.Lock()
			r.FailLogin++
			r.mu.Unlock()
		}
		return
	}
	r.mu.Lock()
	r.Connected++
	r.mu.Unlock()
	c.Collect(r)
}
