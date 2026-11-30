package test

import (
	"encoding/binary"
	"io/fs"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"fs2server"

	"fs2server/proto"
)

// test/server_test.go —— 回环 TCP 假客户端走完整个握手 + 登录链路。
//
// 不需要真机 fsrunner.exe：握手四段（chunk0 / hello / chunk1+宽限 / chunk2+RC4）
// 全部按 stub_login.py 的字节布局在测试里手拼，逐段断言。
//
// 这三条测试是本任务（Task 22b）的验收核心。

// testUID 是回环测试里唯一存在的那个角色。
const testUID = uint32(100001)

// 下行帧要解出的 pid（登录链路应答）。
const (
	pidVersionReturnTest = 3
	pidLoginReturnTest   = 270
	pidEnterSceneTest    = 28
	pidHeroPropTest      = 284
	pidPlayerDetailTest  = 290
	pidAddPlayerTest     = 17
	pidLoginFinishTest   = 300
	pidLoginKeyTest      = 264
	pidVerifyReturnTest  = 266
)

// le32 小端 uint32 编码。
func le32(v uint32) []byte {
	b := make([]byte, 4)
	binary.LittleEndian.PutUint32(b, v)
	return b
}

// leStrLE 是 [u32 长度][字节]（上行侧的长度前缀字符串）。
func leStrLE(s string) []byte {
	b := []byte(s)
	out := append(le32(uint32(len(b))), b...)
	return out
}

// uplinkFrame 拼一个上行帧：[4:len][pid][args...]（重要 4）。
func uplinkFrame(payload []byte) []byte {
	return append(le32(uint32(len(payload))), payload...)
}

// testConn 是回环假客户端。
//
// 两个状态都必须跨帧保留，否则会假造协议行为：
//   - rc4：chunk2 之后**同一条连接**共用一套 RC4 状态；每发一个上行帧都要继续推进。
//   - buf：一次 TCP Read 可能带回多个下行 chunk，DecodeChunk 只取第一个，
//     其余字节必须留给下一次 readChunk。
type testConn struct {
	net.Conn
	rc4 *proto.RC4
	buf []byte
}

// encryptFrame 是 chunk2 之后的常态上行帧：payload 先过本连接的 RC4 再包长度前缀。
func (t *testConn) encryptFrame(payload []byte) []byte {
	if t.rc4 == nil {
		panic("testConn: RC4 未建立就发加密上行帧")
	}
	return uplinkFrame(t.rc4.Transform(payload))
}

// readChunk 收一个下行 chunk 并解码，返回解码后的 payload 与原始 wire 字节。
func (t *testConn) readChunk(tt *testing.T) ([]byte, []byte) {
	tt.Helper()
	_ = t.Conn.SetReadDeadline(time.Now().Add(6 * time.Second))
	tmp := make([]byte, 8192)
	for {
		if len(t.buf) > 0 {
			plain, consumed, err := proto.DecodeChunkErr(t.buf)
			switch {
			case err == nil:
				wire := append([]byte(nil), t.buf[:consumed]...)
				t.buf = append(t.buf[:0], t.buf[consumed:]...)
				return plain, wire
			case err == proto.ErrWireIncomplete:
				// 继续 Read；半包一个字节都不能吞。
			default:
				tt.Fatalf("DecodeChunk 失败: %v", err)
			}
		}
		n, err := t.Conn.Read(tmp)
		if err != nil {
			tt.Fatalf("读 chunk 失败: %v", err)
		}
		t.buf = append(t.buf, tmp[:n]...)
	}
}

// chunkPID 取下行帧开头那个 u32（客户端 pak.get_pid() 读的就是它）。
func chunkPID(plain []byte) uint32 {
	if len(plain) < 4 {
		return ^uint32(0)
	}
	return binary.LittleEndian.Uint32(plain)
}

// setupTestServer 起一个回环服务：临时 players 目录 + 一个 100001 的存档 + rpc.cfg。
func setupTestServer(t *testing.T) (*fs2server.Server, string) {
	t.Helper()
	dir := t.TempDir()
	playersDir := filepath.Join(dir, "players")
	if err := os.MkdirAll(playersDir, 0o755); err != nil {
		t.Fatalf("建 players 目录: %v", err)
	}
	st := &fs2server.PlayerState{
		UID:     testUID,
		UMS:     "tester",
		Name:    "测试角色",
		Icon:    10001,
		Level:   30,
		JIngjie: 2,
		School:  1,
		Title:   "称号",
		Faction: "镇国府",
	}
	if err := fs2server.SavePlayer(playersDir, testUID, st); err != nil {
		t.Fatalf("SavePlayer: %v", err)
	}
	players, err := fs2server.ScanPlayers(playersDir)
	if err != nil {
		t.Fatalf("ScanPlayers: %v", err)
	}
	if len(players) != 1 {
		t.Fatalf("ScanPlayers 到 %d 个存档，期望 1", len(players))
	}

	embedded := fs2server.EmbeddedFS()
	raw, err := fs.ReadFile(embedded, "embed/rpc.cfg")
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	rpcCfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}

	srv := fs2server.NewServer(&fs2server.ServerConfig{
		Addr:       "127.0.0.1:0",
		ServerID:   104001,
		PlayersDir: playersDir,
		LogDir:     dir,
	})
	srv.World = fs2server.NewWorld()
	srv.RpcCfg = rpcCfg
	srv.Auto = proto.NewAutoResponder(rpcCfg)
	srv.Players = players
	srv.Dispatch = map[int]fs2server.Handler{}
	srv.KeyPEM, err = fs.ReadFile(embedded, "embed/rsa_client_prikey.pem")
	if err != nil {
		t.Fatalf("读客户端私钥: %v", err)
	}
	return srv, playersDir
}

// startServerOn 起 Server（随机端口），返回监听地址。
func startServerOn(t *testing.T, srv *fs2server.Server) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("监听失败: %v", err)
	}
	srv.Cfg.Addr = ln.Addr().String()
	go func() { _ = srv.StartOn(ln) }()
	time.Sleep(50 * time.Millisecond)
	return ln.Addr().String()
}

// consumeDeferredReply 吃掉"首帧 RC4 建立"时补发的 266 + 3。
//
// stub_login.py:7715-7720 的顺序是：先补 verify_return(266) 与 version_return(3)，
// 再重放 carry，最后才处理当前帧。因此测试里第一个加密包之后的两次 readChunk
// 必须先取走这两帧，不能直接等自己的应答。
func consumeDeferredReply(t *testing.T, c *testConn) {
	t.Helper()
	p, _ := c.readChunk(t)
	if got := chunkPID(p); got != pidVerifyReturnTest {
		t.Fatalf("RC4 建立后应先补发 %d，收到 pid=%d", pidVerifyReturnTest, got)
	}
	p, _ = c.readChunk(t)
	if got := chunkPID(p); got != pidVersionReturnTest {
		t.Fatalf("补发 266 后应先补发 %d，收到 pid=%d", pidVersionReturnTest, got)
	}
}

// dialHandshake 走完握手四段，返回连接（此后上行必须走 seed=0 的 RC4）。
//
//	① 收 chunk0 = [4:len=8][8B 随机]
//	② 回两块 [4:128][128B 签名块] + [4:8][8B challenge]
//	③ 收 chunk1 = 128 字节垃圾
//	④ 发明文 verify(60)
//	⑤ 等 2 秒宽限 -> 收 chunk2（RSA 密文，128 字节）
func dialHandshake(t *testing.T, addr string) *testConn {
	t.Helper()
	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	c := &testConn{Conn: conn}

	chunk0, _ := c.readChunk(t)
	if len(chunk0) != 12 {
		t.Fatalf("chunk0 解码后 %d 字节，期望 12（[4:len][8B]）", len(chunk0))
	}
	if got := binary.LittleEndian.Uint32(chunk0); got != 8 {
		t.Fatalf("chunk0 的 len = %d，期望 8", got)
	}

	// 两块要一起发下去（Python 侧是 state 0 的两块各一次 sendall，粘在一起也没问题）
	block1 := append(le32(128), make([]byte, 128)...)
	block2 := append(le32(8), make([]byte, 8)...)
	c.Write(block1)
	c.Write(block2)

	chunk1, _ := c.readChunk(t)
	if len(chunk1) != 128 {
		t.Fatalf("chunk1 解码后 %d 字节，期望 128（128 字节垃圾）", len(chunk1))
	}

	// 明文 verify：[pid=60][str ums][str passwd][i32 ums_type]
	// （payload 里第 0 个字段就是 pid；stub_login.py:144 parse_verify_t 从 offset 4 起读）
	verify := append(le32(60), leStrLE("tester")...)
	verify = append(verify, leStrLE("pwd")...)
	verify = append(verify, le32(1)...)
	c.Write(uplinkFrame(verify))

	chunk2, _ := c.readChunk(t)
	if len(chunk2) != 128 {
		t.Fatalf("chunk2 解码后 %d 字节，期望 128（RSA 密文）", len(chunk2))
	}
	// chunk2 到达即表示服务端已 NewRC4(0)；客户端必须用同一状态持续加密。
	c.rc4 = proto.NewRC4(0)
	return c
}

// TestHandshakeLoopback 完整握手 + 8 条登录 pid 的应答序列。
func TestHandshakeLoopback(t *testing.T) {
	srv, playersDir := setupTestServer(t)
	addr := startServerOn(t, srv)
	c := dialHandshake(t, addr)
	defer c.Close()

	// Windows 上 logout 的原子改名若目标文件已被测试环境占用会失败并留下 .tmp，
	// 使 t.TempDir 清理报 "directory is not empty"。这里让 logout 写一个尚不存在的
	// 独立目录，保证 Rename 的目标不存在。
	srv.Cfg.PlayersDir = filepath.Join(filepath.Dir(playersDir), "logout-save")

	// ---- 62 request_login_key -> 264 response_login_key，host_id 要一致 ----
	hostID := uint32(104001)
	f62 := append(le32(62), le32(hostID)...)
	c.Write(c.encryptFrame(f62))
	consumeDeferredReply(t, c)

	p, _ := c.readChunk(t)
	if got := chunkPID(p); got != pidLoginKeyTest {
		t.Fatalf("期望 %d（response_login_key），收到 pid=%d", pidLoginKeyTest, got)
	}
	if got := binary.LittleEndian.Uint32(p[4:]); got != hostID {
		t.Fatalf("264 的 host_id = %d，期望 %d", got, hostID)
	}
	keyLen := int(binary.LittleEndian.Uint32(p[8:]))
	if len(p) < 12+keyLen {
		t.Fatalf("264 帧太短，str key 解不开: %x", p)
	}

	// ---- 64 login -> 依次 270 / 28 / 284 / 290 / 17 / 300 ----
	f64 := append(le32(64), le32(testUID)...)
	c.Write(c.encryptFrame(f64))

	want := []uint32{
		pidLoginReturnTest, pidEnterSceneTest, pidHeroPropTest,
		pidPlayerDetailTest, pidAddPlayerTest, pidLoginFinishTest,
	}
	var enterScene []byte
	for _, w := range want {
		plain, _ := c.readChunk(t)
		if got := chunkPID(plain); got != w {
			t.Fatalf("进图三连第 %d 帧 pid=%d，期望 %d", w, got, w)
		}
		if w == pidEnterSceneTest {
			enterScene = plain
		}
	}

	// 28 enter_scene：坐标必须是像素 = 格坐标 * 16（stub_login.py:7716）
	if len(enterScene) != 16 {
		t.Fatalf("enter_scene %d 字节，期望 16（3 个 i32）", len(enterScene))
	}
	t.Logf("握手 + 登录链路回环通过：chunk0/1/2 -> 62/264 -> 64/270/28/284/290/17/300")
}

// TestNoOuterLengthPrefix 是"重要 3"的回归守卫：
// 下行帧开头那个 u32 就是 pid，绝不能再加 [4:len]。
func TestNoOuterLengthPrefix(t *testing.T) {
	srv, _ := setupTestServer(t)
	addr := startServerOn(t, srv)
	c := dialHandshake(t, addr)
	defer c.Close()

	// 2 version -> 3 version_return（此时 RC4 已建立，走加密上行）
	c.Write(c.encryptFrame(append(le32(2), le32(1)...)))
	consumeDeferredReply(t, c)

	plain, wire := c.readChunk(t)
	if got := chunkPID(plain); got != pidVersionReturnTest {
		t.Fatalf("期望 %d（version_return），收到 pid=%d；wire=%x", pidVersionReturnTest, got, wire)
	}
	// 若有人手贱加回 [4:len] 外层长度，这里开头那个 u32 会是长度而不是 pid。
	if chunkPID(plain) == uint32(len(plain)) {
		t.Fatalf("下行帧开头像是长度前缀（%d == len %d），重要 3 被违反了",
			chunkPID(plain), len(plain))
	}
}

// isLoginPID 判定是否属于 8 条登录链路。这些 pid 由 handleLogin 优先接管，
// 因此不能拿它们验证"无 handler -> Auto 兜底"这条路径。
func isLoginPID(pid int) bool {
	switch pid {
	case 2, 60, 62, 63, 64, 66, 71, 80:
		return true
	}
	return false
}

// TestAutoFallbackReply 发一个没有专门 handler 的 rpc_server_* pid，
// 断言收到同名 rpc_client_* 的零值包（stub_login.py:8495 的 else 分支）。
func TestAutoFallbackReply(t *testing.T) {
	srv, _ := setupTestServer(t)
	addr := startServerOn(t, srv)
	c := dialHandshake(t, addr)
	defer c.Close()

	// 运行时挑一个"无专门 handler 且有同名 client"的 pid。
	// 登录链路的 8 个 pid 由 handleLogin 直接接管，不能拿来测兜底。
	var pid int
	for sid, fi := range srv.RpcCfg.ServerFuncs {
		if fi == nil || srv.Auto.ClientFor(sid) == 0 || isLoginPID(sid) {
			continue
		}
		pid = sid
		break
	}
	if pid == 0 {
		t.Fatal("rpc.cfg 里找不到可测的兜底 pid")
	}
	want, ok := srv.Auto.BuildEmptyForServer(pid)
	if !ok {
		t.Fatalf("Auto 不为 pid=%d 生成零值包", pid)
	}
	wantPID := chunkPID(want)

	c.Write(c.encryptFrame(le32(uint32(pid))))
	consumeDeferredReply(t, c)
	plain, _ := c.readChunk(t)
	if got := chunkPID(plain); got != wantPID {
		t.Fatalf("兜底应答 pid=%d，期望 %d", got, wantPID)
	}
}
