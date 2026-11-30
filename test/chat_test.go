package test

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/proto"
)

// TestChatBroadcastToScene 是两个真实 actor 进同一 Scene 后，A 发言 B 收到
// rpc_server_chat(393)、A 自己不收到（excludeUID 语义）的端到端验证。
//
// 断言要点：不只断言"收到 >=4 字节"，必须断言帧头小端等于 393，
// 否则任何垃圾帧都会让测试假绿（Task 16 M6 记过同类缺陷）。
func TestChatBroadcastToScene(t *testing.T) {
	cfg := loadChatCfg(t)
	forb := fs2server.LoadForbidFilter()
	w := fs2server.NewWorld()
	sc := &fs2server.Scene{ID: 1001, Members: map[uint32]*fs2server.SceneMember{}, World: w}
	w.RegisterScene(sc)

	a := newChatActor(t, 100001, "a")
	b := newChatActor(t, 100002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1001, a, 100, 100)
	w.JoinScene(1001, b, 105, 105)

	cs := &handlers.ChatService{World: w, Cfg: cfg, Forbids: forb}
	cs.HandleClientChat(a, chatClientArgs(2, "a", "hello world"))

	frame, ok := readFrame(t, b)
	if !ok {
		t.Fatal("B 未收到任何帧")
	}
	if got := framePID(t, frame); got != 393 {
		t.Fatalf("B 收到帧头 %d，期望 393 (rpc_server_chat)", got)
	}

	// excludeUID：发言者自己不应收到
	select {
	case self := <-a.Out:
		t.Fatalf("A 收到了给自己的帧（应被 excludeUID 排除）：% x", self)
	default:
	}
}

// TestChatForbidFilter 直接单测禁词过滤器：关键词、干净文本、正则三条路径。
func TestChatForbidFilter(t *testing.T) {
	f := fs2server.LoadForbidFilter()
	if f == nil {
		t.Fatal("LoadForbidFilter 返回 nil")
	}
	if f.KeywordCount() == 0 {
		t.Fatal("关键词词表为空，embed/forbid_keywords.txt 未加载")
	}
	if f.RegxCount() == 0 && f.ChatCount() == 0 {
		t.Fatal("正则词表为空，forbid_regx.txt / forbid_chat.txt 未加载")
	}

	// 关键词路径：forbid_keywords.txt 含 "fuck"
	if hit, src := f.Hit("fuck"); !hit {
		t.Fatal(`Hit("fuck") = false，期望命中 forbid_keywords.txt`)
	} else if src == "" {
		t.Fatal(`Hit("fuck") 命中但 src 为空`)
	}

	// 干净文本：不应命中任何词表
	if hit, _ := f.Hit("你好"); hit {
		t.Fatal(`Hit("你好") = true，干净文本被误判`)
	}

	// 正则路径：forbid_regx.txt 第一行是 法輪功 的多变体正则
	if hit, src := f.Hit("法轮功"); !hit {
		t.Fatalf(`Hit("法轮功") = false，forbid_regx.txt 第一行正则未命中（src=%q）`, src)
	} else if src == "" {
		t.Fatal(`Hit("法轮功") 命中但 src 为空`)
	}
}

// TestChatForbidReplacesWithBroadcast 禁词命中时改发 rpc_server_broadcast(392)，
// 且消息体为空（不回显原消息）。
func TestChatForbidReplacesWithBroadcast(t *testing.T) {
	cfg := loadChatCfg(t)
	forb := fs2server.LoadForbidFilter()
	w := fs2server.NewWorld()
	sc := &fs2server.Scene{ID: 1002, Members: map[uint32]*fs2server.SceneMember{}, World: w}
	w.RegisterScene(sc)

	a := newChatActor(t, 200001, "a")
	b := newChatActor(t, 200002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1002, a, 50, 50)
	w.JoinScene(1002, b, 52, 52)

	cs := &handlers.ChatService{World: w, Cfg: cfg, Forbids: forb}
	cs.HandleClientChat(a, chatClientArgs(2, "a", "fuck you"))

	frame, ok := readFrame(t, b)
	if !ok {
		t.Fatal("B 未收到任何帧")
	}
	got := framePID(t, frame)
	if got != 392 {
		t.Fatalf("B 收到帧头 %d，期望 392 (rpc_server_broadcast)", got)
	}
	// rpc_server_broadcast(392) 的有效负载是 [int32 len][string]，禁词命中时必须是空串
	if len(frame) != 8 {
		t.Fatalf("392 帧长度 %d，期望 8（4 字节帧头 + 4 字节空串长度）", len(frame))
	}
	if l := binary.LittleEndian.Uint32(frame[4:8]); l != 0 {
		t.Fatalf("392 帧消息长度 %d，期望 0（禁词原文不得回显）", l)
	}
}

// chatClientArgs 构造 rpc_client_chat(387) 的 UnpackCall 输出：[int32 频道, chat_t map]。
func chatClientArgs(channel int32, name, msg string) []interface{} {
	ct := map[string]interface{}{
		"uid": int32(100001), "name": name, "channel": channel,
		"poptype": int32(0), "message": msg,
	}
	return []interface{}{channel, ct}
}

func newChatActor(t *testing.T, uid uint32, name string) *fs2server.PlayerActor {
	t.Helper()
	return &fs2server.PlayerActor{
		UID:   uid,
		State: &fs2server.PlayerState{UID: uid, Name: name},
		In:    make(chan fs2server.Msg, 10),
		Out:   make(chan []byte, 10),
	}
}

func loadChatCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	if cfg.ByName("rpc_server_chat") == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_chat")
	}
	return cfg
}

// readFrame 从 actor Out 取一帧；channel 为空返回 (nil,false)。
func readFrame(t *testing.T, a *fs2server.PlayerActor) ([]byte, bool) {
	t.Helper()
	select {
	case f := <-a.Out:
		return f, true
	default:
		return nil, false
	}
}

func framePID(t *testing.T, frame []byte) uint32 {
	t.Helper()
	if len(frame) < 4 {
		t.Fatalf("帧过短 %d 字节", len(frame))
	}
	return binary.LittleEndian.Uint32(frame[:4])
}
