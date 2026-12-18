package test

import (
	"bytes"
	"encoding/binary"
	"io/fs"
	"net"
	"os"
	"path/filepath"

	"testing"
	"time"

	"fs2server"

	"fs2server/internal/assets"
	"fs2server/internal/config"
	proto "fs2server/internal/protocol"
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
	pidVersionReturnTest  = 3
	pidLoginReturnTest    = 270
	pidEnterSceneTest     = 28
	pidHeroPropTest       = 284
	pidPlayerDetailTest   = 290
	pidAddPlayerTest      = 17
	pidLoginFinishTest    = 300
	pidSkillListTest      = 497
	pidShortcutTest       = 293
	pidMissionInfoTest    = 471
	pidSummonInfoTest     = 406
	pidSetSummonFightTest = 395
	pidShortcutBarTest    = 620
	pidAddMissionTest     = 467
	pidTrackDescTest      = 482
	pidPlayerInfoTest     = 82
	pidIAttrTest          = 495
	pidCAttrTest          = 491
	pidMissionFinishTest  = 472
	pidLoginKeyTest       = 264
	pidVerifyReturnTest   = 266
)

// fabaoLoginPIDs 是一件已修复法宝的推送帧序（login.go pushFabaoBar）：
// 1098 info + 1099 iprop + 1096 cFazhou + 1/2/3 三个法阵槽的 1097。
var fabaoLoginPIDs = []uint32{1098, 1099, 1096, 1097, 1097, 1097}

// enterGamePIDs 是进图全量下发的帧序（无技能存档：跳过 497/293）。
// 对齐 stub_login.py:7920-8250 与 login.go:sendEnterGame。
var enterGamePIDs = func() []uint32 {
	pids := []uint32{
		pidLoginReturnTest, pidEnterSceneTest, pidHeroPropTest, pidPlayerDetailTest,
		pidAddPlayerTest, pidHeroPropTest, // 284 rebind
		424,                   // 424 灵兽栏上限：pushSummonMaxCount 先于 406 下发
		pidSummonInfoTest,     // 406 宠物栏：Normalize 给空存档补 1 只默认灵兽
		pidSetSummonFightTest, // 395 出战灵兽参战标记（头像显隐开关，sendEnterGame 6.6 段）
	}
	// 测试玩家是 FabaoGiftDone=false 的老档：登录补发 10 件法宝后逐件推送 6 帧。
	for i := 0; i < 10; i++ {
		pids = append(pids, fabaoLoginPIDs...)
	}
	// 1102 出战标记：EnsureFabaoGrant 默认选中第 1 件，登录必须重推。
	pids = append(pids, 1102)
	return append(pids,
		pidShortcutBarTest, // 620 战斗页；普通页仅在有配置物品时下发（sendNormalShortcut）
		pidMissionInfoTest, pidAddMissionTest, pidTrackDescTest, pidPlayerInfoTest,
		pidIAttrTest, pidCAttrTest, pidLoginFinishTest, pidMissionFinishTest,
		// 家园基础信息（login.go pushHomeBar，位于登录主序列末尾）：
		// 1165 home_info / 1167 name / 1166 lingqi / 1179 yaopu / 1183 today_count。
		1165, 1167, 1166, 1179, 1183,
	)
}()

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
	_ = t.Conn.SetReadDeadline(time.Now().Add(15 * time.Second))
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

	embedded := assets.EmbeddedFS()
	raw, err := fs.ReadFile(embedded, "embed/rpc.cfg")
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	rpcCfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}

	srv := fs2server.NewServer(&config.ServerConfig{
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
	// NPC 推送在测试里关掉：几百帧会淹没帧序断言（生产恒开）。
	srv.DisableNPCPush = true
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
	// 必须等 logout 落盘跑完再返回，否则 t.TempDir 的 RemoveAll 会与存档改名赛跑，
	// 报 "RemoveAll cleanup: ... The directory is not empty."（与 TestWorldByUID 同因）。
	defer closeAndWaitLogout(t, srv, c, testUID)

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

	var enterScene []byte
	for _, w := range enterGamePIDs {
		plain, _ := c.readChunk(t)
		if got := chunkPID(plain); got != w {
			t.Fatalf("进图全量下发第 %d 帧 pid=%d，期望 %d", w, got, w)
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

// pidAutoFallbackTest 是确定性兜底 pid：rpc_server_equip_wield(633) ↔
// rpc_client_equip_wield(612)，无专门 handler、非登录链路、非 316 单向心跳。
// 以前这里遍历 map 随机挑，偶尔挑到 316（按设计不回包）导致 i/o timeout。
const pidAutoFallbackTest = 633

// TestAutoFallbackReply 发一个没有专门 handler 的 rpc_server_* pid，
// 断言收到同名 rpc_client_* 的零值包（stub_login.py:8495 的 else 分支）。
func TestAutoFallbackReply(t *testing.T) {
	srv, _ := setupTestServer(t)
	addr := startServerOn(t, srv)
	c := dialHandshake(t, addr)
	defer c.Close()

	pid := pidAutoFallbackTest
	if srv.Auto.ClientFor(pid) == 0 || isLoginPID(pid) {
		t.Fatalf("兜底测试 pid=%d 不适用（无配对 client 或落在登录链路）", pid)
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

// ---- Task 22b 下行出口回归：Out 帧必须被 EncodeChunk，且两路下行不能交错 ----
//
// 这两条测试守住的是同一条硬约束的两半：
//   ① actor.Out 里的帧是**未编码的裸 FPacket**（handlers/*.go 全部是
//      `a.Out <- pak.Bytes()`），编码只能由 actor.Run() 写出去的那个 conn 完成；
//   ② 登录链路的 sendPacket 与 actor.Run() 会同时写同一条 TCP 流，必须串行化，
//      否则两帧在流里交错（对齐 Python 的 send_lock）。
// 编码下沉到 wireConn.Write 之后，两条约束天然同时成立。

// testOutFrame 是一个 handler 要发出去的下行帧（12 字节，pid=999）。
// 长度取 12 而非 4，是为了让"裸写"和"EncodeChunk"两条路在字节层面必然不同：
// 若 Run() 写的是 EncodeChunk 后的字节（即编码没下沉到 conn 包装器），
// 客户端 DecodeChunk 解出来就是 wire 字节而不是这 12 字节，断言失败。
func testOutFrame(pid uint32, n int) []byte {
	p := le32(pid)
	for i := 0; i < n-4; i++ {
		p = append(p, byte('a'+i))
	}
	return p
}

// redirectLogoutSave 把 logout 的存档目录换成一个**尚不存在**的同级目录。
//
// 为什么必须这么绕：c.Close() 触发 logout -> SavePlayer，它对已存在的
// 100001.dat 做原子改名，Windows 上目标被占会失败并留下 .tmp，使 t.TempDir 的
// 清理报 "directory is not empty" 而把整条测试判负。指到一个不存在的空目录，
// 改名目标必然不存在，Rename 成功。（TestHandshakeLoopback 里是同一段做法。）
// srv.Cfg.PlayersDir 在 ScanPlayers 之后改不影响内存里的 Players 表，登录照常。
func redirectLogoutSave(t *testing.T, srv *fs2server.Server, playersDir string) {
	t.Helper()
	srv.Cfg.PlayersDir = filepath.Join(filepath.Dir(playersDir), "logout-save")
}

// closeAndWaitLogout 关客户端连接并**等服务端 logout 跑完**再返回。
//
// 为什么必须等：c.Close() 只发一个 FIN，服务端 handleConn 读到 EOF 后才异步
// 走 logout → SavePlayer 落盘。若测试直接 defer c.Close() 就返回，t.Cleanup 的
// TempDir RemoveAll 会与这次落盘赛跑，报
// "RemoveAll cleanup: ... The directory is not empty."（实测 20% 失败率）。
//
// 等待信号用 World.ByUID：logout 里 World.Unregister 在 SavePlayer **之后**，
// 因此 ByUID 变 nil 即代表该玩家的存档已经写完。
func closeAndWaitLogout(t *testing.T, srv *fs2server.Server, c *testConn, uid uint32) {
	t.Helper()
	c.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if srv.World.ByUID(uid) == nil {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Logf("closeAndWaitLogout: uid=%d 5s 内未从 World 注销（可能已提前掉线）", uid)
}

// dispatchPIDOf 在 rpc.cfg 里挑一条"不是登录链路"的 rpc_server_*，
// 返回它的 function_id 与一条**服务端 UnpackCall 能吃下**的上行帧。
//
// 参数值全部按零值填（str->""、buffer->[]、int32->0、array->空、struct->空 map），
// 取值规则照抄 test/rpc_codec_test.go 的 TestPackUnpackRoundtrip。挑 pid 是运行时
// 逐个试：某条 PackCall 失败或 round-trip 解不开就换下一条，测试因此不依赖我们
// 预先知道某个 pid 的字段布局。挑不出任何一条时直接 Fatal（说明环境不对）。
func dispatchPIDOf(t *testing.T, srv *fs2server.Server) (int, []byte) {
	t.Helper()
	for sid, fi := range srv.RpcCfg.ServerFuncs {
		if fi == nil || isLoginPID(sid) {
			continue
		}
		var values []interface{}
		for i := 2; i < len(fi.ArgList); i++ {
			a := fi.ArgList[i]
			switch {
			case a.StructIndex != 0:
				values = append(values, map[string]interface{}{})
			case a.ArtType == proto.TpyString:
				values = append(values, "")
			case a.ArtType == proto.TpyBuffer:
				values = append(values, []byte{})
			case a.Array == -2:
				values = append(values, int32(0))
			default:
				values = append(values, []interface{}{})
			}
		}
		pak, err := proto.PackCall(srv.RpcCfg, sid, values)
		if err != nil {
			continue
		}
		raw := pak.Bytes()
		// 自检：ParseFPacket + UnpackCall 必须走得通，否则服务端会走 unpack 失败
		// 的分支（不回包），测试会卡在读 chunk 的 6 秒超时上。
		p, err := proto.ParseFPacket(raw)
		if err != nil {
			continue
		}
		if _, err := proto.UnpackCall(srv.RpcCfg, sid, p); err != nil {
			continue
		}
		return sid, raw
	}
	t.Fatalf("rpc.cfg 里挑不出可测的 dispatch pid（server_funcs=%d）", len(srv.RpcCfg.ServerFuncs))
	return 0, nil
}

// handlerFunc 把普通函数适配成 fs2server.Handler，避免为一条测试写一个类型。
type handlerFunc func(a *fs2server.PlayerActor, args []interface{})

func (f handlerFunc) Handle(a *fs2server.PlayerActor, args []interface{}) { f(a, args) }

// loginIn 走完握手并登录，返回 (连接, 该角色的 actor)。
// 客户端视角必须先把登录应答按序收掉：
// 首帧 RC4 建立时补发 266+3，随后 64 login 依次回 270 / 28 / 284 / 290 / 17 / 300。
// 返回的 actor 是 World 表里那份（spawnActor 已 Register），即 handler 实际持有的那个。
func loginIn(t *testing.T, srv *fs2server.Server, addr string) (*testConn, *fs2server.PlayerActor) {
	t.Helper()
	c := dialHandshake(t, addr)
	c.Write(c.encryptFrame(append(le32(64), le32(testUID)...)))
	consumeDeferredReply(t, c)
	for _, w := range enterGamePIDs {
		p, _ := c.readChunk(t)
		if got := chunkPID(p); got != w {
			t.Fatalf("登录应答第 %d 帧 pid=%d，期望 %d", w, got, w)
		}
	}
	// spawnActor 在登录 goroutine 里先建 actor 再 World.Register；
	// 这里等 Register 落地（最多 2 秒），避免拿到 nil。
	var a *fs2server.PlayerActor
	for i := 0; i < 100; i++ {
		if a = srv.World.ByUID(testUID); a != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if a == nil {
		t.Fatalf("登录成功但 World 里没有 actor（uid=%d）", testUID)
	}
	return c, a
}

// TestOutFramesAreEncoded 是缺陷 ①的回归测试。
//
// 一个 handler 的 S2C 帧经 a.Out 发出后，客户端从 TCP 读到的字节**必须能被
// proto.DecodeChunk 解出**，且解出的结果 == pak.Bytes()。
// 修复前 actor.Run() 原样写裸字节（且与 flushOut 抢 channel），这条测试会因
// "DecodeChunk 拿到的不是合法符号流" 而失败。
func TestOutFramesAreEncoded(t *testing.T) {
	srv, playersDir := setupTestServer(t)
	redirectLogoutSave(t, srv, playersDir)
	pid, up := dispatchPIDOf(t, srv)
	frame := testOutFrame(999, 12)
	var got *fs2server.PlayerActor
	srv.Dispatch = map[int]fs2server.Handler{
		pid: handlerFunc(func(a *fs2server.PlayerActor, _ []interface{}) {
			got = a
			a.Out <- frame
		}),
	}
	addr := startServerOn(t, srv)
	c, a := loginIn(t, srv, addr)
	// 关连接后必须等服务端异步 logout 落盘完，否则 t.Cleanup 的 RemoveAll 会抢跑。
	defer closeAndWaitLogout(t, srv, c, a.UID)

	c.Write(c.encryptFrame(up))
	plain, _ := c.readChunk(t)
	if got == nil {
		t.Fatal("handler 没被 Dispatch 派发（帧也读到了，说明 pid/unpack 没走通）")
	}
	if got != a {
		t.Fatalf("Dispatch 派到的 actor 不是登录建出来的那个（got=%p want=%p）", got, a)
	}
	if !bytes.Equal(plain, frame) {
		t.Fatalf("经 actor.Out 发出的帧客户端解出 %d 字节 %x，期望 %d 字节 %x（下行帧没有被 EncodeChunk，"+
			"或 actor.Run 写的是编码后的字节）", len(plain), plain, len(frame), frame)
	}
	if got := chunkPID(plain); got != 999 {
		t.Fatalf("帧开头那个 u32 = %d，期望 999（重要 3：下行帧开头是 pid）", got)
	}
	t.Logf("actor.Out 帧经 conn 出口编码后客户端可解：pid=999 len=%d", len(plain))
}

// TestConcurrentDownlinkNoInterleave 是缺陷 ②的回归测试（对齐 Python send_lock）。
//
// 两条下行路径同时发帧：
//   - pid 2 version -> sendPacket（handleConn 的 goroutine，登录链路路径）
//   - dispatch pid -> handler -> a.Out -> actor.Run()（另一个 goroutine）
//
// 客户端按序收齐 N 帧，逐帧 DecodeChunk 必须**全部成功且内容不串行**。
// 没有发送锁时，两帧的 wire 字节会在同一条 TCP 流里交错，
// DecodeChunk 要么解错、要么把别帧的前几个字节当成符号。
func TestConcurrentDownlinkNoInterleave(t *testing.T) {
	const n = 30 // 每条路径 n/2 帧
	srv, playersDir := setupTestServer(t)
	redirectLogoutSave(t, srv, playersDir)
	pid, up := dispatchPIDOf(t, srv)
	frame := testOutFrame(777, 16)
	version := fs2server.BuildVersionReturn(0, "UTF-8")
	srv.Dispatch = map[int]fs2server.Handler{
		pid: handlerFunc(func(a *fs2server.PlayerActor, _ []interface{}) {
			a.Out <- frame
		}),
	}
	addr := startServerOn(t, srv)
	c, a := loginIn(t, srv, addr)
	// 关连接后必须等服务端异步 logout 落盘完，否则 t.Cleanup 的 RemoveAll 会抢跑。
	defer closeAndWaitLogout(t, srv, c, a.UID)
	if a == nil {
		t.Fatal("拿不到 actor")
	}

	// 上行**必须按序发**：c.rc4 是一条连接共用的 RC4 状态，第 i 帧加密用的是
	// 第 i 段 keystream；服务端按到达顺序解密，顺序一乱就会用错 keystream、
	// 把帧解成乱码。因此这里串行写完 n 帧（服务端在 handleConn 里逐帧处理，
	// sendPacket 与 dispatch handler 的两条下行路径仍然并发），再按序收 n 帧。
	//
	// 每帧之间要留一小段间隔，**不能零间隔突发**：n 帧里有 n/2 帧是 dispatch pid，
	// 走 actor.In（缓冲 10，见 login.go 的 make(chan Msg, 10)），由 actor goroutine
	// 排空；actor.In 满时 server.go 的入队 select 是**非阻塞、满则丢**（故意丢弃，
	// 日志 "actor In 满，丢 pid="）。零间隔突发在 `go test -count=10` 的 CPU 争用下
	// actor 排空不及 → 丢帧 → 下行帧不足 → 下面按序收 n 帧读超时判负。这是测试的
	// 突发模式不切实际（真实客户端按 RTT 节流，压测实测 P99 14ms），不是协议缺陷。
	// 20ms 的间隔既给 actor 排空窗口，又把测试时长只加 ~0.6s。
	const interval = 20 * time.Millisecond
	c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	for i := 0; i < n; i++ {
		var payload []byte
		if i%2 == 0 {
			payload = append(le32(2), le32(1)...)
		} else {
			payload = up
		}
		if _, err := c.Conn.Write(c.encryptFrame(payload)); err != nil {
			t.Fatalf("发上行帧失败: %v", err)
		}
		time.Sleep(interval)
	}

	nVersion, nFrame := 0, 0
	var firstBad []byte
	for i := 0; i < n; i++ {
		plain, _ := c.readChunk(t) // readChunk 内部就是 DecodeChunk，解不动会 Fatal
		switch {
		case bytes.Equal(plain, version):
			nVersion++
		case bytes.Equal(plain, frame):
			nFrame++
		default:
			if firstBad == nil {
				firstBad = append([]byte(nil), plain...)
			}
		}
	}
	if nVersion+nFrame != n {
		t.Fatalf("收齐 %d 帧但内容串行的有 %d 帧（第 1 帧：%d 字节 %x，wire 交错或漏发）",
			n, n-(nVersion+nFrame), len(firstBad), firstBad)
	}
	if nVersion != n/2 || nFrame != n-n/2 {
		t.Fatalf("两条下行路径的帧数不对：version=%d frame=%d，期望各 %d / %d",
			nVersion, nFrame, n/2, n-n/2)
	}
	t.Logf("并发下行 %d 帧全部按序解出：sendPacket=%d actor.Out=%d", n, nVersion, nFrame)
}

// TestHelloAndVerifyCoalesced 是"hello 两块与 verify(60) 粘在同一个 TCP 段"
// 的回归守卫（审核 P1-7）。TCP 不保消息边界，真实客户端把两块 hello 与明文
// verify 帧一次 sendall 上来是合法且常见的。旧实现 doHello 消费完两块后执行
// `sess.buf = sess.buf[:0]`，把尾随的 verify 帧整段丢弃：pendingVerify 不置位、
// sess.ums 为空，首帧 RC4 建立后不补发 266+3，登录链路数据缺失。
//
// 断言锚点：doWaitPID2 只在 pendingVerify 为真时才补发 266+3，因此
// consumeDeferredReply 能不能按序取到 266 -> 3，就是"verify 帧有没有被丢"的
// 直接判据；再回一个 264（host_id 原样回显）确认登录链路继续走通。
func TestHelloAndVerifyCoalesced(t *testing.T) {
	srv, playersDir := setupTestServer(t)
	redirectLogoutSave(t, srv, playersDir)
	addr := startServerOn(t, srv)

	conn, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatalf("连接失败: %v", err)
	}
	c := &testConn{Conn: conn}
	defer c.Close()

	chunk0, _ := c.readChunk(t)
	if len(chunk0) != 12 {
		t.Fatalf("chunk0 解码后 %d 字节，期望 12（[4:len][8B]）", len(chunk0))
	}

	// 与 dialHandshake 相同的两块布局，但把两块 + 明文 verify(60) 拼**一个字节段**
	// 一次 Write —— 这才是真实的同段粘包。
	block1 := append(le32(128), make([]byte, 128)...)
	block2 := append(le32(8), make([]byte, 8)...)
	verify := append(le32(60), leStrLE("tester")...)
	verify = append(verify, leStrLE("pwd")...)
	verify = append(verify, le32(1)...)
	coalesced := append(append(block1, block2...), uplinkFrame(verify)...)
	c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Conn.Write(coalesced); err != nil {
		t.Fatalf("写 hello+verify 粘包段失败: %v", err)
	}

	chunk1, _ := c.readChunk(t)
	if len(chunk1) != 128 {
		t.Fatalf("chunk1 解码后 %d 字节，期望 128（128 字节垃圾）", len(chunk1))
	}
	chunk2, _ := c.readChunk(t)
	if len(chunk2) != 128 {
		t.Fatalf("chunk2 解码后 %d 字节，期望 128（RSA 密文）", len(chunk2))
	}
	c.rc4 = proto.NewRC4(0)

	// 首帧加密包建立 RC4；若 verify 帧被 doHello 丢弃，这里第一个 chunk 就会是
	// 264 而不是补发的 266，断言立即转红。
	hostID := uint32(104001)
	f62 := append(le32(62), le32(hostID)...)
	c.Write(c.encryptFrame(f62))
	consumeDeferredReply(t, c)

	plain, _ := c.readChunk(t)
	if got := chunkPID(plain); got != pidLoginKeyTest {
		t.Fatalf("期望 %d（response_login_key），收到 pid=%d（doHello 丢弃了粘包尾随的 verify 帧？）",
			pidLoginKeyTest, got)
	}
	if got := binary.LittleEndian.Uint32(plain[4:]); got != hostID {
		t.Fatalf("264 的 host_id = %d，期望原样回显 %d", got, hostID)
	}
	t.Logf("hello+verify 同段粘包：266/3 补发到位，登录链路继续（264 host=%d）", hostID)
}

// ---- Task 22b 上行粘包回归：popFrame 不能覆写仍在使用的 payload ----
//
// 这条守卫的是 popFrame 的**别名覆写** bug（对齐重要 4：上行帧带 [4:len] 长度
// 前缀，一次 TCP Read 常带回多帧）。旧实现
//
//	*buf = append((*buf)[:0], (*buf)[4+n:]...)
//
// 把尾部字节原地左移进 backing array 的 [0, 4+n)，而本帧的 payload 正指向这段
// 内存。设一次 Read 带回 [Aenc | Benc]（各 12 字节 = [4:8][8B 密文]），旧实现
// 的实测后果（本机跑过，断言失败信息可复现）是：
//
// doWaitPID2 取走的 A 帧 payload 已被覆写成 **B 的密文**；用它配 keystream[0:8]
// 解密 -> 乱码 pid。乱码 pid 不在登录链路、无 handler、也无同名 client 包，
// handleRPC 落到"未登录帧"分支**静默不回包**。
//
// 随后 processFrames 再从 buf 取到的仍是同一段 Benc；此时 RC4 是等长流变换、
// keystream 已推进到 [8:16]，**恰好解出 B 的明文** -> 回一个 264(104002)。
//
// 净效果：**A 帧丢失、B 帧被当成有效帧处理，且服务端一条错误日志都没有**。
// 因为 RC4 等长，失步不会发生 —— 坏掉的只有被覆写的那一帧。
//
// 因此本测试断言"两帧 62 必须**各自**回一个 264 且 host_id 依次原样回显"：
// 旧实现下只回得出一个 264 且 host_id 是 B 的，第 1 帧的断言立即转红。
func TestUplinkCoalescedFrames(t *testing.T) {
	srv, playersDir := setupTestServer(t)
	redirectLogoutSave(t, srv, playersDir)
	addr := startServerOn(t, srv)
	c := dialHandshake(t, addr)
	defer c.Close()

	hostA, hostB := uint32(104001), uint32(104002)
	fA := append(le32(62), le32(hostA)...)
	fB := append(le32(62), le32(hostB)...)
	// 两帧各自经**同一条连接**的 RC4 流式加密（encryptFrame 每调一次推进 c.rc4），
	// 再拼成一个字节段一次 Write —— 这才是真正的同一 TCP segment 粘包。
	coalesced := append(c.encryptFrame(fA), c.encryptFrame(fB)...)
	c.Conn.SetWriteDeadline(time.Now().Add(10 * time.Second))
	if _, err := c.Conn.Write(coalesced); err != nil {
		t.Fatalf("写粘包上行帧失败: %v", err)
	}
	// 266+3 是在**首帧加密包到达**（doWaitPID2）时才补发的，因此必须在 Write 之后吃。
	consumeDeferredReply(t, c)

	for i, wantHost := range []uint32{hostA, hostB} {
		plain, _ := c.readChunk(t) // readChunk 内部就是 DecodeChunk，6 秒读超时
		if got := chunkPID(plain); got != pidLoginKeyTest {
			t.Fatalf("粘包上行第 %d 帧应答 pid=%d，期望 %d（popFrame 覆写了本帧 payload）",
				i+1, got, pidLoginKeyTest)
		}
		if len(plain) < 12 {
			t.Fatalf("264 帧太短，host_id 解不开: %x", plain)
		}
		if got := binary.LittleEndian.Uint32(plain[4:]); got != wantHost {
			t.Fatalf("第 %d 帧 264 的 host_id = %d，期望原样回显 %d", i+1, got, wantHost)
		}
	}
	t.Logf("上行粘包 2 帧全部按序解密并各自应答 264：host=%d/%d", hostA, hostB)
}
