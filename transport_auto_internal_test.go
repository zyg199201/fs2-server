package fs2server

import (
	"fs2server/internal/config"
	"math"
	"testing"
)

// TestTransportAutoTriggerOnStand 站在传送点上应当自动完成传送。
//
// 真机现象（用户 2026-12-07）：走到 (549,195) 的传送阵上站着，无法进入。
//
// 根因：客户端只在**点击小地图**（panel2/main_ui/smap_panel.lua.dec:272/277
// 的 on_hero_goto）时调用 get_dest 判定一次传送阵；玩家自己走到传送点上
// 站着，客户端不会主动检测（它既不发 498，也不做任何事）。服务端完全被动，
// 于是表现为"站上去毫无反应"。
//
// 修复：服务端在每次坐标落点（498 绝对上报 / 37 积分）后检查是否踩在传送点上，
// 命中则主动投递传送。
//
// 判定口径必须与客户端一致（context2.lua.dec 的 get_dest）：
//
//	dx*dx + dy*dy < 36     即距离 < 6 格
//	且只看 type == "场景"  的条目（npc 类型由菜单播，不自动触发）
func TestTransportAutoTriggerOnStand(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	// 传送点 index=1: 1002(506,194) -> 1005(35,134)，type=场景
	st := &PlayerState{UID: 21, Name: "站桩者", SceneState: SceneState{SceneID: 1002, PosX: 506, PosY: 195}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, float32(506), float32(195))
	sess := &session{s: s, actor: a}
	s.registerSession(21, sess)
	s.SceneTransport = testTransportFile()

	// 站在传送点上（距离 1 格 < 6）
	s.Transport().maybeAutoTransport(st, sess)

	if len(a.In) == 0 {
		t.Fatal("踩在传送点上应自动投递传送")
	}
	m, ok := (<-a.In).(reenterSceneMsg)
	if !ok {
		t.Fatal("应投递 reenterSceneMsg")
	}
	if m.sceneID != 1005 || m.x != 35 || m.y != 134 {
		t.Fatalf("传送目标应为 scene=1005 (35,134)，实得 scene=%d (%d,%d)", m.sceneID, m.x, m.y)
	}
}

// TestTransportAutoTriggerDistance 6 格内触发、6 格外不触发（与客户端同口径）。
func TestTransportAutoTriggerDistance(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)
	s.SceneTransport = testTransportFile()

	newSess := func(uid uint32, x, y int32) (*PlayerState, *session) {
		st := &PlayerState{UID: uid, SceneState: SceneState{SceneID: 1002, PosX: x, PosY: y}}
		a := NewPlayerActor(st, nil)
		s.World.Register(a)
		s.World.JoinScene(1002, a, float32(x), float32(y))
		sess := &session{s: s, actor: a}
		s.registerSession(uid, sess)
		return st, sess
	}

	// 距 (506,194) 恰好 5 格 -> 触发
	st1, sess1 := newSess(31, 511, 194)
	s.Transport().maybeAutoTransport(st1, sess1)
	if len(sess1.actor.In) == 0 {
		t.Fatal("5 格（<6）应触发传送")
	}

	// 距 (506,194) 恰好 7 格 -> 不触发
	st2, sess2 := newSess(32, 513, 194)
	s.Transport().maybeAutoTransport(st2, sess2)
	if len(sess2.actor.In) != 0 {
		t.Fatal("7 格（>=6）不应触发传送")
	}
}

// TestTransportAutoTriggerSkipsFlying 飞行中踩到传送点不得触发（用户明确要求）。
func TestTransportAutoTriggerSkipsFlying(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)
	s.SceneTransport = testTransportFile()

	st := &PlayerState{UID: 41, SceneState: SceneState{SceneID: 1002, PosX: 506, PosY: 194}, FlyState: FlyState{FlySpeed: 14}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, float32(506), float32(194))
	sess := &session{s: s, actor: a}
	s.registerSession(41, sess)

	s.Transport().maybeAutoTransport(st, sess)
	if len(a.In) != 0 {
		t.Fatal("飞行中踩到传送点不应触发传送（应继续飞）")
	}
}

// TestTransportAutoTriggerOnlySceneType npc 类型不自动触发（与客户端 get_dest 一致）。
func TestTransportAutoTriggerOnlySceneType(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	d := &SceneTransportDataFile{}
	d.Entries = []*SceneTransportEntry{{
		Start: "1002,549,195", Dest: "1005,90,89",
		StartScene: 1002, StartX: 549, StartY: 195,
		DestScene: 1005, DestX: 90, DestY: 89,
		Type: "npc", // npc 类型由菜单触发，不自动
	}}
	s.SceneTransport = d

	st := &PlayerState{UID: 51, SceneState: SceneState{SceneID: 1002, PosX: 549, PosY: 195}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(1002, a, float32(549), float32(195))
	sess := &session{s: s, actor: a}
	s.registerSession(51, sess)

	s.Transport().maybeAutoTransport(st, sess)
	if len(a.In) != 0 {
		t.Fatal("npc 类型的传送点不应自动触发（客户端 get_dest 只处理 type=场景）")
	}
}

// TestTransportAutoTriggerNoPingPong 传送落点若仍在另一个传送点的触发区，
// 不应立即再次传送（防止 1002 -> 5019 -> 1002 的来回弹）。
func TestTransportAutoTriggerNoPingPong(t *testing.T) {
	s := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	s.World = NewWorld()
	s.Teams = NewTeamManager(s.World, nil)

	d := &SceneTransportDataFile{}
	d.Entries = []*SceneTransportEntry{
		{Start: "1002,506,194", Dest: "5019,54,15",
			StartScene: 1002, StartX: 506, StartY: 194,
			DestScene: 5019, DestX: 54, DestY: 15, Type: "场景"},
		{Start: "5019,59,11", Dest: "1002,512,188",
			StartScene: 5019, StartX: 59, StartY: 11,
			DestScene: 1002, DestX: 512, DestY: 188, Type: "场景"},
	}
	s.SceneTransport = d

	st := &PlayerState{UID: 61, SceneState: SceneState{SceneID: 5019, PosX: 54, PosY: 15}}
	a := NewPlayerActor(st, nil)
	s.World.Register(a)
	s.World.JoinScene(5019, a, float32(54), float32(15))
	sess := &session{s: s, actor: a}
	s.registerSession(61, sess)

	// 刚被传送进来：落点距出口 (59,11) 约 6.4 格，正好在触发半径外
	dist := math.Hypot(59-54, 11-15)
	t.Logf("落点到出口距离 = %.2f 格", dist)

	// 立刻检查：应锁存，不触发
	s.Transport().markTransportLanding(st.UID, 5019)
	s.Transport().maybeAutoTransport(st, sess)
	if len(a.In) != 0 {
		t.Fatal("刚传送落地不应立刻再触发（否则会在两个场景间来回弹）")
	}
}
