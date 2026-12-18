package test

// chat_channels_test.go 覆盖 2026-12-10 喊话系统按频道分流修复：
// 当前 / 队伍 / 团队 / 世界 / 传音(392 与 393) / 家族兜底 / 系统频道防护，
// 以及"发言者本人必须收到自己的消息"这一硬约束。

import (
	"testing"

	"fs2server"
	"fs2server/handlers"
	"fs2server/internal/protocol"
)

// drainAll 排空若干 actor 的 Out：登录进场帧（290/17/82）先清掉，
// 后面的断言只针对聊天帧。
func drainAll(actors ...*fs2server.PlayerActor) {
	for _, a := range actors {
		for {
			select {
			case <-a.Out:
			default:
				goto next
			}
		}
	next:
	}
}

// assertChatFrame 读一帧并断言它是 fid wantPID 的 chat_t，且频道/正文符合预期。
func assertChatFrame(t *testing.T, cfg *proto.RpcConfig, a *fs2server.PlayerActor,
	wantPID uint32, wantChannel int32, wantMsg string) {
	t.Helper()
	frame, ok := readFrame(t, a)
	if !ok {
		t.Fatalf("uid=%d 未收到任何帧", a.State.UID)
	}
	if got := framePID(t, frame); got != wantPID {
		t.Fatalf("uid=%d 收到帧头 %d，期望 %d", a.State.UID, got, wantPID)
	}
	ct, ok := unpackChatFrame(t, cfg, frame, wantPID)
	if !ok {
		t.Fatalf("uid=%d 的 %d 帧解不出 chat_t", a.State.UID, wantPID)
	}
	if ch := chatFieldInt32(ct, "channel"); ch != wantChannel {
		t.Fatalf("uid=%d chat_t.channel = %d，期望 %d", a.State.UID, ch, wantChannel)
	}
	if msg := chatFieldString(ct, "message"); msg != wantMsg {
		t.Fatalf("uid=%d chat_t.message = %q，期望 %q", a.State.UID, msg, wantMsg)
	}
}

// assertNoChatFrame 断言 actor 没有收到聊天帧（Out 已排空的前提下）。
func assertNoChatFrame(t *testing.T, a *fs2server.PlayerActor, why string) {
	t.Helper()
	if frame, ok := readFrame(t, a); ok {
		t.Fatalf("%s：uid=%d 不应收到帧，实际收到 % x", why, a.State.UID, frame)
	}
}

// TestChatCurrentEchoesToScene 当前频道只投同场景成员，且发言者本人要收到回显。
func TestChatCurrentEchoesToScene(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1101, Members: map[uint32]*fs2server.SceneMember{}, World: w})
	w.RegisterScene(&fs2server.Scene{ID: 1102, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 110001, "a")
	b := newChatActor(t, 110002, "b")
	c := newChatActor(t, 110003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1101, a, 10, 10)
	w.JoinScene(1101, b, 12, 12)
	w.JoinScene(1102, c, 20, 20)
	drainAll(a, b, c)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelCurrent, "hi current"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelCurrent, "hi current")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelCurrent, "hi current")
	assertNoChatFrame(t, c, "异场景玩家")
}

// TestChatTeamOnlyMembers 队伍频道只投队伍成员（含发言者），场景内的非队员收不到。
func TestChatTeamOnlyMembers(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.RegisterScene(&fs2server.Scene{ID: 1201, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 120001, "a")
	b := newChatActor(t, 120002, "b")
	c := newChatActor(t, 120003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1201, a, 10, 10)
	w.JoinScene(1201, b, 12, 12)
	w.JoinScene(1201, c, 14, 14)
	drainAll(a, b, c)

	if tm.HandleCreate(a.UID) == nil {
		t.Fatal("建队失败")
	}
	if !tm.HandleJoin(b.UID, a.UID) {
		t.Fatal("b 加入队伍失败")
	}

	cs := &handlers.ChatService{World: w, Cfg: cfg, Teams: tm}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelTeam, "hi team"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelTeam, "hi team")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelTeam, "hi team")
	assertNoChatFrame(t, c, "非队员")
}

// TestChatGroupOnlyMembers 团队频道与队伍同源（TeamManager），仅频道号不同。
func TestChatGroupOnlyMembers(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	tm := fs2server.NewTeamManager(w, nil)
	w.RegisterScene(&fs2server.Scene{ID: 1301, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 130001, "a")
	b := newChatActor(t, 130002, "b")
	c := newChatActor(t, 130003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1301, a, 10, 10)
	w.JoinScene(1301, b, 12, 12)
	w.JoinScene(1301, c, 14, 14)
	drainAll(a, b, c)

	if tm.HandleCreate(a.UID) == nil {
		t.Fatal("建队失败")
	}
	if !tm.HandleJoin(b.UID, a.UID) {
		t.Fatal("b 加入队伍失败")
	}

	cs := &handlers.ChatService{World: w, Cfg: cfg, Teams: tm}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelGroup, "hi group"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelGroup, "hi group")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelGroup, "hi group")
	assertNoChatFrame(t, c, "非队员")
}

// TestChatTeamWithoutTeamEchoesSelfOnly 不在队伍时队伍频道降级为仅回显发言者，
// 不能静默吞掉玩家消息。
func TestChatTeamWithoutTeamEchoesSelfOnly(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1401, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 140001, "a")
	b := newChatActor(t, 140002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1401, a, 10, 10)
	w.JoinScene(1401, b, 12, 12)
	drainAll(a, b)

	cs := &handlers.ChatService{World: w, Cfg: cfg, Teams: fs2server.NewTeamManager(w, nil)}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelTeam, "solo team"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelTeam, "solo team")
	assertNoChatFrame(t, b, "非队员")
}

// TestChatWorldAllOnline 世界频道投全服在线（含发言者与异场景玩家）。
func TestChatWorldAllOnline(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1501, Members: map[uint32]*fs2server.SceneMember{}, World: w})
	w.RegisterScene(&fs2server.Scene{ID: 1502, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 150001, "a")
	b := newChatActor(t, 150002, "b")
	c := newChatActor(t, 150003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1501, a, 10, 10)
	w.JoinScene(1501, b, 12, 12)
	w.JoinScene(1502, c, 20, 20)
	drainAll(a, b, c)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelWorld, "hi world"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelWorld, "hi world")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelWorld, "hi world")
	assertChatFrame(t, cfg, c, 387, handlers.ChannelWorld, "hi world")
}

// TestChatBroadcast393AllOnline 传音频道从 393 普通入口进来时也按全服投递。
func TestChatBroadcast393AllOnline(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1601, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 160001, "a")
	b := newChatActor(t, 160002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1601, a, 10, 10)
	w.JoinScene(1601, b, 12, 12)
	drainAll(a, b)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelBroadcast, "hi broadcast"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelBroadcast, "hi broadcast")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelBroadcast, "hi broadcast")
}

// TestChatServerBroadcast392 传音的真实入口：fid 392 rpc_server_broadcast 只带正文，
// 频道由服务端固定为传音，全服在线（含发言者）都收到。
func TestChatServerBroadcast392(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1701, Members: map[uint32]*fs2server.SceneMember{}, World: w})
	w.RegisterScene(&fs2server.Scene{ID: 1702, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 170001, "a")
	b := newChatActor(t, 170002, "b")
	c := newChatActor(t, 170003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1701, a, 10, 10)
	w.JoinScene(1702, b, 20, 20)
	w.JoinScene(1702, c, 22, 22)
	drainAll(a, b, c)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	// 392 的 UnpackCall 产出只有 1 个 string（array 槽位被结构性丢弃）。
	cs.HandleClientBroadcast(a, []interface{}{"hi 392"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelBroadcast, "hi 392")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelBroadcast, "hi 392")
	assertChatFrame(t, cfg, c, 387, handlers.ChannelBroadcast, "hi 392")
}

// TestChatFactionFallsBackToScene 家族频道：家族系统未实现前按同场景兜底（含发言者），
// 异场景玩家收不到。等玩家自建家族成员表落地后本测试应改为按家族投递。
func TestChatFactionFallsBackToScene(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1801, Members: map[uint32]*fs2server.SceneMember{}, World: w})
	w.RegisterScene(&fs2server.Scene{ID: 1802, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 180001, "a")
	b := newChatActor(t, 180002, "b")
	c := newChatActor(t, 180003, "c")
	w.Register(a)
	w.Register(b)
	w.Register(c)
	w.JoinScene(1801, a, 10, 10)
	w.JoinScene(1801, b, 12, 12)
	w.JoinScene(1802, c, 20, 20)
	drainAll(a, b, c)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelFaction, "hi faction"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelFaction, "hi faction")
	assertChatFrame(t, cfg, b, 387, handlers.ChannelFaction, "hi faction")
	assertNoChatFrame(t, c, "异场景玩家")
}

// TestChatSystemPlayerSpeechIgnored 系统频道只能服务端下发；
// 玩家从 393 伪造系统频道发言必须被忽略（连发言者自己也不回显）。
func TestChatSystemPlayerSpeechIgnored(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	w.RegisterScene(&fs2server.Scene{ID: 1901, Members: map[uint32]*fs2server.SceneMember{}, World: w})

	a := newChatActor(t, 190001, "a")
	b := newChatActor(t, 190002, "b")
	w.Register(a)
	w.Register(b)
	w.JoinScene(1901, a, 10, 10)
	w.JoinScene(1901, b, 12, 12)
	drainAll(a, b)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleClientChat(a, []interface{}{handlers.ChannelSystem, "fake system"})

	assertNoChatFrame(t, a, "伪造系统消息的发言者")
	assertNoChatFrame(t, b, "同场景玩家")
}

// TestChatServerChatDeliversSystemChannel 服务端主动下发系统频道消息（成汤之乱公告口径）
// 必须能在目标玩家的系统页签显示。
func TestChatServerChatDeliversSystemChannel(t *testing.T) {
	cfg := loadChatCfg(t)
	w := fs2server.NewWorld()
	a := newChatActor(t, 200001, "a")
	w.Register(a)
	drainAll(a)

	cs := &handlers.ChatService{World: w, Cfg: cfg}
	cs.HandleServerChat(a, []interface{}{handlers.ChannelSystem, "system notice"})

	assertChatFrame(t, cfg, a, 387, handlers.ChannelSystem, "system notice")
}
