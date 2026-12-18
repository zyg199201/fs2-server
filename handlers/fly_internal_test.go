package handlers

import (
	proto "fs2server/internal/protocol"
	worldcfg "fs2server/internal/world"
	"math"
	"testing"

	"fs2server"
)

// fly_internal_test.go —— 飞行系统 6 条 C2S 的守卫测试。

type flyFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
}

func newFlyFixture(t *testing.T, inBattle func(uint32) bool) *flyFixture {
	t.Helper()
	cfg := loadFabaoCfg(t)
	st := &fs2server.PlayerState{UID: 93001, Name: "fly-test", SceneState: fs2server.SceneState{PosX: 10, PosY: 20}}
	if !fs2server.EnsureFlyGrant(st) {
		t.Fatal("测试前置：飞行器补发失败（配置未加载？）")
	}
	a := &fs2server.PlayerActor{
		UID:        st.UID,
		State:      st,
		PlayersDir: t.TempDir(),
		In:         make(chan fs2server.Msg, 4),
		Out:        make(chan []byte, 32),
	}
	d := map[int]Handler{}
	RegisterFlyHandlers(d, cfg, inBattle, nil, nil)
	return &flyFixture{cfg: cfg, st: st, actor: a, dispatch: d}
}

// call 调 handler 并解出它发出的全部 S2C 帧。
func (f *flyFixture) call(t *testing.T, fid int, args []interface{}) [][]interface{} {
	t.Helper()
	h := f.dispatch[fid]
	if h == nil {
		t.Fatalf("fid %d 未注册", fid)
	}
	h.Handle(f.actor, args)
	var out [][]interface{}
	for {
		select {
		case b := <-f.actor.Out:
			pak, err := proto.ParseFPacket(b)
			if err != nil {
				t.Fatalf("解析回包失败: %v", err)
			}
			vals, err := proto.UnpackCall(f.cfg, int(pak.PID()), pak)
			if err != nil {
				t.Fatalf("解包 fid=%d 失败: %v", pak.PID(), err)
			}
			out = append(out, vals)
		default:
			return out
		}
	}
}

func TestFlyPanelReq(t *testing.T) {
	f := newFlyFixture(t, nil)
	out := f.call(t, 790, nil)
	if len(out) != 1 {
		t.Fatalf("790 应回 1 帧，实得 %d", len(out))
	}
	panel, ok := out[0][0].(map[string]interface{})
	if !ok {
		t.Fatalf("785 参数类型=%T want map", out[0][0])
	}
	if panel["cur_tool"] != f.st.CurFlyTool {
		t.Errorf("cur_tool=%v want=%q", panel["cur_tool"], f.st.CurFlyTool)
	}
	tools, _ := panel["tools"].([]interface{})
	if len(tools) != len(f.st.FlyTools) {
		t.Fatalf("tools 数量=%d want=%d", len(tools), len(f.st.FlyTools))
	}
}

func TestSetFlyToolPersists(t *testing.T) {
	f := newFlyFixture(t, nil)
	target := f.st.FlyTools[1].Type
	out := f.call(t, 792, []interface{}{target})
	if f.st.CurFlyTool != target {
		t.Fatalf("CurFlyTool=%q want=%q", f.st.CurFlyTool, target)
	}
	if len(out) != 1 {
		t.Fatalf("792 应回 785，实得 %d 帧", len(out))
	}
	// SaveAfter 把 SaveMsg 投进了 In：应用后读回存档，确认切换已落盘。
	select {
	case m := <-f.actor.In:
		m.Apply(f.st, f.actor)
	default:
		t.Fatal("792 未投递落盘消息")
	}
	got, err := fs2server.LoadPlayer(f.actor.PlayersDir, f.st.UID)
	if err != nil {
		t.Fatalf("读回存档: %v", err)
	}
	if got.CurFlyTool != target {
		t.Fatalf("重载后 CurFlyTool=%q want=%q", got.CurFlyTool, target)
	}
}

func TestSetFlyToolRejectsUnowned(t *testing.T) {
	f := newFlyFixture(t, nil)
	before := f.st.CurFlyTool
	out := f.call(t, 792, []interface{}{"FX99999"})
	if f.st.CurFlyTool != before {
		t.Fatalf("非法 type 不应切换，实得 %q", f.st.CurFlyTool)
	}
	if len(out) != 0 {
		t.Fatalf("非法 type 不应回包，实得 %d 帧", len(out))
	}
	if len(f.actor.In) != 0 {
		t.Fatal("非法 type 不应落盘")
	}
}

func TestTryFlyStart(t *testing.T) {
	f := newFlyFixture(t, nil)
	out := f.call(t, 794, nil)
	if len(out) != 1 {
		t.Fatalf("794 应回 786，实得 %d 帧", len(out))
	}
	targets, ok := out[0][0].([]interface{})
	if !ok || len(targets) != 1 {
		t.Fatalf("786 targets=%v", out[0][0])
	}
	info := targets[0].(map[string]interface{})
	if info["target"] != int32(f.st.UID) {
		t.Errorf("786 target=%v want=%d", info["target"], f.st.UID)
	}
	cfg, _ := worldcfg.FlyItemConfigByType(f.st.CurFlyTool)
	if info["aircraftid"] != cfg.FlyToolID {
		t.Errorf("786 aircraftid=%v want=%d", info["aircraftid"], cfg.FlyToolID)
	}
	if out[0][1] != flyMoveSpeed(cfg.Speed) {
		t.Errorf("786 speed=%v want=%d（配置 %d%% × 走速换算为格/秒）",
			out[0][1], flyMoveSpeed(cfg.Speed), cfg.Speed)
	}
}

// TestFlyMoveSpeedIsWalkSpeedPercent 守住换算口径：飞行速度 = 走路速度 × 百分比。
// 客户端 do_flight 把 786 的 speed 直接写进 fchar.get_fly_speed()，与
// get_run_speed() 同一单位；走路速度与 applyMovePath 同源（默认 6 格/秒）。
// 旧实现写死基数 3（speed×3/100），240% 只给到 7 格/秒，比跑步还快不了多少。
func TestFlyMoveSpeedIsWalkSpeedPercent(t *testing.T) {
	walk := float64(fs2server.MoveSpeedHundredths()) / 100
	if walk <= 0 {
		t.Fatal("走路速度必须为正")
	}
	for _, percent := range []int32{100, 180, 220, 240} {
		want := int32(math.Round(walk * float64(percent) / 100))
		if want < 1 {
			want = 1
		}
		if got := flyMoveSpeed(percent); got != want {
			t.Fatalf("flyMoveSpeed(%d%%)=%d want %d（走路速度 %.2f 格/秒）",
				percent, got, want, walk)
		}
	}
	// 默认配置（600 = 6 格/秒）下 220% 必须是 13（6×2.2=13.2），
	// 与旧实现写死基数 3 算出的 6 区分开。
	if fs2server.MoveSpeedHundredths() == 600 && flyMoveSpeed(220) != 13 {
		t.Fatalf("默认走速下 220%% 应为 13，实得 %d", flyMoveSpeed(220))
	}
	// 百分比必须真正线性生效：240% 必须严格快于 180%。
	if flyMoveSpeed(240) <= flyMoveSpeed(180) {
		t.Fatal("240% 飞行速度必须大于 180%")
	}
	// 异常百分比要兜底，不能把客户端推成瞬移。
	if got := flyMoveSpeed(0); got < 1 {
		t.Fatalf("flyMoveSpeed(0)=%d want >=1", got)
	}
	if got, want := flyMoveSpeed(100000), int32(walk)*flySpeedPercentCap/100; got != want {
		t.Fatalf("flyMoveSpeed 未按 %d%% 封顶: got=%d want=%d", flySpeedPercentCap, got, want)
	}
}

func TestTryFlyStartRejectedInBattle(t *testing.T) {
	f := newFlyFixture(t, func(uint32) bool { return true })
	out := f.call(t, 794, nil)
	if len(out) != 0 {
		t.Fatalf("战斗中不应下发 786，实得 %d 帧", len(out))
	}
}

func TestTryFlyStartNoTool(t *testing.T) {
	f := newFlyFixture(t, nil)
	f.st.CurFlyTool = ""
	out := f.call(t, 794, nil)
	if len(out) != 0 {
		t.Fatalf("无坐骑不应下发 786，实得 %d 帧", len(out))
	}
}

func TestFlyEndSends784(t *testing.T) {
	f := newFlyFixture(t, nil)
	out := f.call(t, 793, nil)
	if len(out) != 1 {
		t.Fatalf("fid 793 应回 784，实得 %d 帧", len(out))
	}
	targets, ok := out[0][0].([]interface{})
	if !ok || len(targets) != 1 || targets[0] != int32(f.st.UID) {
		t.Fatalf("fid 793 784 targets=%v", out[0][0])
	}
	if out[0][1] != f.st.PosX || out[0][2] != f.st.PosY {
		t.Errorf("fid 793 784 坐标=(%v,%v) want=(%d,%d)",
			out[0][1], out[0][2], f.st.PosX, f.st.PosY)
	}
}

func TestFlyEnd789NoEcho(t *testing.T) {
	f := newFlyFixture(t, nil)
	out := f.call(t, 789, nil)
	if len(out) != 0 {
		t.Fatalf("789 是落地完成回报，不应再回 784（否则 789↔784 循环），实得 %d 帧", len(out))
	}
}

func TestSetAutoFlyEcho(t *testing.T) {
	f := newFlyFixture(t, nil)
	out := f.call(t, 791, []interface{}{int32(1)})
	if len(out) != 1 || out[0][0] != int32(1) {
		t.Fatalf("791 应回 788[1]，实得 %v", out)
	}
}

// TestTryFlyStartIdempotent 重复的 794 只能下发一次 786。
//
// 根因（真机 2026-12-07 11:15:37，uid=100003 起飞后彻底卡死、一个包都不再发）：
// 客户端会在快速连点/自动飞行/状态回调重入时重复发 rpc_server_try_fly_start。
// 每次回 786 都会让客户端对同一个 fchar 再执行一次 do_flight，
// 反复重置飞行轨迹与 fchar+0x334 速度，最终主线程卡死在飞行协程里。
// 日志佐证：31 次起飞中 5 次进入"60 秒内无任何上报"状态，
// 且都发生在 5 秒内连续起降之后。
func TestTryFlyStartIdempotent(t *testing.T) {
	f := newFlyFixture(t, func(uint32) bool { return false })

	flying := map[uint32]bool{}
	setFlying := func(uid uint32, v bool) bool {
		if v {
			flying[uid] = true
		} else {
			delete(flying, uid)
		}
		return true
	}
	isFlying := func(uid uint32) bool { return flying[uid] }

	// 用带飞行状态钩子的 handler 覆盖默认注册。
	h := TryFlyStart{flyHandler{Cfg: f.cfg, SetFlying: setFlying, IsFlying: isFlying}}

	startFID := f.cfg.ByName("rpc_client_fly_start").ID
	framesFor := func(fn func()) int {
		fn()
		n := 0
		for {
			select {
			case <-f.actor.Out:
				n++
			default:
				return n
			}
		}
	}

	// 第一次起飞：应下发 786（1 帧），并置位飞行。
	first := framesFor(func() { h.Handle(f.actor, nil) })
	if first != 1 {
		t.Fatalf("首次起飞应下发 1 帧 786，实际 %d 帧", first)
	}
	if !flying[f.st.UID] {
		t.Fatal("首次起飞后应置位飞行标记")
	}

	// 第二次（重复）：不应再下发 786。
	second := framesFor(func() { h.Handle(f.actor, nil) })
	if second != 0 {
		t.Fatalf("重复起飞不应再下发 786（会重置客户端飞行轨迹），实际 %d 帧", second)
	}

	// 落地后再起飞：应重新下发。
	setFlying(f.st.UID, false)
	third := framesFor(func() { h.Handle(f.actor, nil) })
	if third != 1 {
		t.Fatalf("落地后再次起飞应下发 1 帧 786，实际 %d 帧", third)
	}
	if pid := startFID; pid == 0 {
		t.Fatal("rpc.cfg 缺 rpc_client_fly_start")
	}
}

// TestFlySpeedRecordedAndCleared 守住飞行速度的生命周期。
//
// 飞行中客户端按 fchar.get_fly_speed()（= 786 的 speed）推进，服务端 37 积分
// 必须用同一个值（quest.go HandleMove 读 PlayerState.FlySpeed）。所以：
//   - 794 下发 786 时必须记录 speed；
//   - 793 请求降落、789 落地完成都必须清零，否则落地后走路会被按飞行速度积分；
//   - FlySpeed 不落盘（msgpack:"-"），重登/重启不能继承。
func TestFlySpeedRecordedAndCleared(t *testing.T) {
	f := newFlyFixture(t, nil)
	cfg, ok := worldcfg.FlyItemConfigByType(f.st.CurFlyTool)
	if !ok {
		t.Fatal("测试前置：CurFlyTool 没有配置")
	}
	want := flyMoveSpeed(cfg.Speed)

	if out := f.call(t, 794, nil); len(out) != 1 {
		t.Fatalf("794 应回 786，实得 %d 帧", len(out))
	}
	if f.st.FlySpeed != want {
		t.Fatalf("起飞后 FlySpeed=%d want=%d（786 下发的格/秒）", f.st.FlySpeed, want)
	}

	// 793 请求降落：立刻清零（落地动画期间不再按飞行速度积分）。
	f.call(t, 793, nil)
	if f.st.FlySpeed != 0 {
		t.Fatalf("793 后 FlySpeed=%d want=0", f.st.FlySpeed)
	}

	// 再起飞 → 789 落地完成清零。
	f.call(t, 794, nil)
	if f.st.FlySpeed != want {
		t.Fatalf("二次起飞后 FlySpeed=%d want=%d", f.st.FlySpeed, want)
	}
	f.call(t, 789, nil)
	if f.st.FlySpeed != 0 {
		t.Fatalf("789 后 FlySpeed=%d want=0", f.st.FlySpeed)
	}

	// 不落盘：存档里不能出现 FlySpeed。
	f.st.FlySpeed = want
	if err := fs2server.SavePlayer(f.actor.PlayersDir, f.st.UID, f.st); err != nil {
		t.Fatalf("存档失败: %v", err)
	}
	got, err := fs2server.LoadPlayer(f.actor.PlayersDir, f.st.UID)
	if err != nil {
		t.Fatalf("读回存档失败: %v", err)
	}
	if got.FlySpeed != 0 {
		t.Fatalf("FlySpeed 不应落盘，读回 %d", got.FlySpeed)
	}
}
