package test

import (
	"encoding/binary"
	socialpkg "fs2server/internal/social"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/handlers"
	proto "fs2server/internal/protocol"
)

// TestChatBroadcastToScene 是两个真实 actor 进同一 Scene 后，A 在世界(WORLD)频道发言，
// B 收到 rpc_client_chat(387) 的 chat_t、A 自己也收到回显的端到端验证。
// （2026-12-10 起 WORLD 按全服在线投递，同场景的 B 自然在受众内。）
//
// 断言要点：帧头小端等于 387，且把帧解回 chat_t 后语义字段与 A 的原文一致 ——
// 不只断言"收到 >=4 字节"，否则任何垃圾帧都会让测试假绿（Task 16 M6 记过同类缺陷）。
func TestChatBroadcastToScene(t *testing.T) {
	cfg := loadChatCfg(t)
	forb := socialpkg.LoadForbidFilter()
	w := fs2server.NewWorld()
	sc := &fs2server.Scene{ID: 1001, Members: map[uint32]*fs2server.SceneMember{}, World: w}
	w.RegisterScene(sc)

	a := newChatActor(t, 100001, "a")
	b := newChatActor(t, 100002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1001, a, 100, 100)
	w.JoinScene(1001, b, 105, 105)

	// S0-8 起 b 进入场景会把 b 的 290/17/82 广播给已在场的 a；这些是进场帧，
	// 不是聊天帧。先排空，后面的 excludeUID 断言只针对"a 不应收到自己的聊天"。
	drainOut := func(p *fs2server.PlayerActor) {
		for {
			select {
			case <-p.Out:
			default:
				return
			}
		}
	}
	drainOut(a)
	drainOut(b)

	cs := &handlers.ChatService{World: w, Cfg: cfg, Forbids: forb}
	cs.HandleClientChat(a, chatClientArgs(2, "hello world"))

	frame, ok := readFrame(t, b)
	if !ok {
		t.Fatal("B 未收到任何帧")
	}
	t.Logf("B 收到的 S2C 帧：% x", frame)
	if got := framePID(t, frame); got != 387 {
		t.Fatalf("B 收到帧头 %d，期望 387 (rpc_client_chat)", got)
	}

	// 解回 chat_t：客户端 chat.lua.dec:234 handler 读的就是这张表
	ct, ok := unpackChatFrame(t, cfg, frame, 387)
	if !ok {
		t.Fatal("387 帧解不出 chat_t")
	}
	if msg := chatFieldString(ct, "message"); msg != "hello world" {
		t.Fatalf("chat_t.message = %q，期望 %q", msg, "hello world")
	}
	if ch := chatFieldInt32(ct, "channel"); ch != 2 {
		t.Fatalf("chat_t.channel = %d，期望 2 (CHANNEL_WORLD)", ch)
	}
	if uid := chatFieldInt32(ct, "uid"); uid != 100001 {
		t.Fatalf("chat_t.uid = %d，期望 100001", uid)
	}
	if name := chatFieldString(ct, "name"); name != "a" {
		t.Fatalf("chat_t.name = %q，期望 %q", name, "a")
	}

	// 发言者回显：客户端不做本地回显，A 必须收到自己刚发的消息。
	// 2026-12-10 频道分流修复后，WORLD(2) 按全服投递，发言者本人也在受众内。
	frameA, hasA := readFrame(t, a)
	if !hasA {
		t.Fatal("A 未收到自己发送的回显帧（发言者必须能在自己的聊天框看到自己的话）")
	}
	t.Logf("A 收到的回显帧：% x", frameA)
	if got := framePID(t, frameA); got != 387 {
		t.Fatalf("A 回显帧头 %d，期望 387 (rpc_client_chat)", got)
	}
	ctA, ok := unpackChatFrame(t, cfg, frameA, 387)
	if ok {
		if msg := chatFieldString(ctA, "message"); msg != "hello world" {
			t.Fatalf("A 回显 chat_t.message = %q，期望 %q", msg, "hello world")
		}
		if ch := chatFieldInt32(ctA, "channel"); ch != 2 {
			t.Fatalf("A 回显 chat_t.channel = %d，期望 2 (CHANNEL_WORLD)", ch)
		}
	}
}

// TestChatForbidFilter 直接单测禁词过滤器：关键词、干净文本、正则三条路径。
func TestChatForbidFilter(t *testing.T) {
	f := socialpkg.LoadForbidFilter()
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

// TestChatForbidReplacesWithBroadcast 禁词命中时改发 rpc_client_broadcast(386)，
// 且 chat_t.message 为空（不回显原消息）。
//
// 断言方式：把收到的帧解回 chat_t 后校验语义字段。旧实现断言的是"帧长恰好 8 字节"，
// 那是裸空串布局下的长度巧合，fid 订正后不成立。
func TestChatForbidReplacesWithBroadcast(t *testing.T) {
	cfg := loadChatCfg(t)
	forb := socialpkg.LoadForbidFilter()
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
	cs.HandleClientChat(a, chatClientArgs(2, "fuck you"))

	frame, ok := readFrame(t, b)
	if !ok {
		t.Fatal("B 未收到任何帧")
	}
	t.Logf("禁词命中后 B 收到的 S2C 帧：% x", frame)
	got := framePID(t, frame)
	if got != 386 {
		t.Fatalf("B 收到帧头 %d，期望 386 (rpc_client_broadcast)", got)
	}

	ct, ok := unpackChatFrame(t, cfg, frame, 386)
	if !ok {
		t.Fatal("386 帧解不出 chat_t")
	}
	if msg := chatFieldString(ct, "message"); msg != "" {
		t.Fatalf("chat_t.message = %q，期望空串（禁词原文不得回显）", msg)
	}
	if ch := chatFieldInt32(ct, "channel"); ch != handlers.ChannelBroadcast {
		t.Fatalf("chat_t.channel = %d，期望 %d (CHANNEL_BROADCAST)", ch, handlers.ChannelBroadcast)
	}
	if uid := chatFieldInt32(ct, "uid"); uid != 200001 {
		t.Fatalf("chat_t.uid = %d，期望 200001", uid)
	}
}

// TestChatServerChatC2SRoundtrip 从客户端视角验证 C2S 入口的 wire 布局：
// 按 fid 393 rpc_server_chat 用 PackCall 打包 (channel, message)，
// 再用 UnpackCall 解回，断言往返一致。
//
// 这是本 fix 的核心风险点：393 的 ArgList 形状是 [ctx, array, int, string]，
// PackCall/UnpackCall 从下标 2 起走会结构性丢弃 array 槽位，因此 values 必须是 2 个。
func TestChatServerChatC2SRoundtrip(t *testing.T) {
	cfg := loadChatCfg(t)
	fi := cfg.ByName("rpc_server_chat")
	if fi == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_chat")
	}
	if fi.ID != 393 {
		t.Fatalf("rpc_server_chat fid = %d，期望 393", fi.ID)
	}
	if n := len(fi.ArgList); n != 4 {
		t.Fatalf("rpc_server_chat ArgList 长度 %d，期望 4（ctx + array + int + string）", n)
	}

	wantChannel := int32(2)
	wantMsg := "你好 world"
	pak, err := proto.PackCall(cfg, fi.ID, []interface{}{wantChannel, wantMsg})
	if err != nil {
		t.Fatalf("PackCall(393): %v", err)
	}
	t.Logf("客户端视角的 393 C2S 帧：% x", pak.Bytes())

	args, err := proto.UnpackCall(cfg, fi.ID, pak)
	if err != nil {
		t.Fatalf("UnpackCall(393): %v", err)
	}
	if len(args) != 2 {
		t.Fatalf("UnpackCall(393) 产出 %d 个值，期望 2（channel + message）", len(args))
	}
	if ch, ok := args[0].(int32); !ok || ch != wantChannel {
		t.Fatalf("往返 channel = %v，期望 %d", args[0], wantChannel)
	}
	if msg, ok := args[1].(string); !ok || msg != wantMsg {
		t.Fatalf("往返 message = %q，期望 %q", args[1], wantMsg)
	}

	// PackCall 对 values 个数不符必须报错，不能静默错打
	if _, err := proto.PackCall(cfg, fi.ID, []interface{}{wantMsg}); err == nil {
		t.Fatal("PackCall(393) 只传 1 个值未报错，期望 values 个数校验失败")
	}
}

// chatClientArgs 构造 C2S 入口 rpc_server_chat(393) 的 UnpackCall 输出：
// (int32 频道, string 正文) 两个值。
//
// fid 393 的 ArgList 是 [ctx, array, int, string]，array 槽位被"从下标 2 起打"
// 的结构丢弃，因此 C2S 方向根本没有 chat_t —— chat_t 只出现在 S2C 出口（387/386）。
func chatClientArgs(channel int32, msg string) []interface{} {
	return []interface{}{channel, msg}
}

// unpackChatFrame 把收到的 S2C 帧解回 rpc_client_* 的 chat_t map。
func unpackChatFrame(t *testing.T, cfg *proto.RpcConfig, frame []byte, wantFID uint32) (map[string]interface{}, bool) {
	t.Helper()
	pak, err := proto.ParseFPacket(frame)
	if err != nil {
		t.Fatalf("ParseFPacket: %v", err)
	}
	args, err := proto.UnpackCall(cfg, int(wantFID), pak)
	if err != nil {
		t.Fatalf("UnpackCall(fid=%d): %v", wantFID, err)
	}
	if len(args) != 1 {
		t.Fatalf("UnpackCall(fid=%d) 产出 %d 个值，期望 1（chat_t）", wantFID, len(args))
	}
	m, ok := args[0].(map[string]interface{})
	if !ok {
		t.Fatalf("UnpackCall(fid=%d) 的值不是 map：%T", wantFID, args[0])
	}
	return m, true
}

func chatFieldString(ct map[string]interface{}, key string) string {
	s, _ := ct[key].(string)
	return s
}

func chatFieldInt32(ct map[string]interface{}, key string) int32 {
	v, _ := ct[key].(int32)
	return v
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
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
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
	if cfg.ByName("rpc_client_chat") == nil {
		t.Fatal("rpc.cfg 缺 rpc_client_chat")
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
