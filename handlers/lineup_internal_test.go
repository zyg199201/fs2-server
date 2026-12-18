package handlers

// lineup_internal_test.go —— 1071/1072 阵法面板 RPC：注册、回包、队长改阵进 339。

import (
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

type lineupFixture struct {
	cfg      *proto.RpcConfig
	st       *fs2server.PlayerState
	actor    *fs2server.PlayerActor
	dispatch map[int]Handler
	tm       *fs2server.TeamManager
}

func newLineupFixture(t *testing.T, uid uint32) *lineupFixture {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	st := &fs2server.PlayerState{UID: uid, Name: "阵法师", Level: 60, JIngjie: 3}
	st.Normalize()
	a := &fs2server.PlayerActor{UID: uid, State: st,
		In: make(chan fs2server.Msg, 16), Out: make(chan []byte, 64)}
	w := fs2server.NewWorld()
	w.Register(a)
	tm := fs2server.NewTeamManager(w, cfg)
	d := map[int]Handler{}
	RegisterTeamHandlers(d, cfg, tm, TeamBattleHooks{})
	return &lineupFixture{cfg: cfg, st: st, actor: a, dispatch: d, tm: tm}
}

func (f *lineupFixture) call(t *testing.T, name string, values []interface{}) {
	t.Helper()
	fi := f.cfg.ByName(name)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", name)
	}
	h := f.dispatch[fi.ID]
	if h == nil {
		t.Fatalf("dispatch 缺 %s(%d)", name, fi.ID)
	}
	pak, err := proto.PackCall(f.cfg, fi.ID, values)
	if err != nil {
		t.Fatalf("PackCall %s: %v", name, err)
	}
	p, err := proto.ParseFPacket(pak.Bytes())
	if err != nil {
		t.Fatalf("ParseFPacket %s: %v", name, err)
	}
	args, err := proto.UnpackCall(f.cfg, fi.ID, p)
	if err != nil {
		t.Fatalf("UnpackCall %s: %v", name, err)
	}
	h.Handle(f.actor, args)
}

func (f *lineupFixture) nextFrame(t *testing.T, fid int) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C: %v", err)
		}
		if int(p.PID()) != fid {
			t.Fatalf("S2C fid=%d，期望 %d", p.PID(), fid)
		}
		return p
	default:
		t.Fatalf("未收到 S2C（期望 %d）", fid)
		return nil
	}
}

func (f *lineupFixture) nextAnyFrame(t *testing.T) *proto.FPacket {
	t.Helper()
	select {
	case b := <-f.actor.Out:
		p, err := proto.ParseFPacket(b)
		if err != nil {
			t.Fatalf("解析 S2C: %v", err)
		}
		return p
	default:
		t.Fatal("S2C 帧队列意外为空")
		return nil
	}
}

// TestLineupHandlers 1071 回 1070 全阵行；1072 写玩家默认阵 + 队长写队伍阵法，
// 依次回 1070（面板刷新）与 1069（默认阵回执）。
func TestLineupHandlers(t *testing.T) {
	const uid = uint32(777001)
	f := newLineupFixture(t, uid)
	if f.tm.HandleCreate(uid) == nil {
		t.Fatal("建队失败")
	}

	// 1071 → 1070：每阵一行 lineup/jingjie/exp/maxExp。
	f.call(t, "rpc_server_lineup_info", nil)
	p := f.nextFrame(t, 1070)
	args, err := proto.UnpackCall(f.cfg, 1070, p)
	if err != nil {
		t.Fatalf("解 1070: %v", err)
	}
	rows, ok := args[0].([]interface{})
	if !ok || len(rows) != 6 {
		t.Fatalf("1070 阵行 = %T len=%d，应为 6 行", args[0], len(rows))
	}
	row0, ok := rows[0].(map[string]interface{})
	if !ok {
		t.Fatalf("1070 行类型 %T", rows[0])
	}
	if row0["lineup"] != int32(1001) || row0["maxExp"] != int32(100) {
		t.Fatalf("1070 首行 = %+v", row0)
	}

	// 1072 设默认阵 1001（同队队长 → 队伍阵法同步）。
	f.call(t, "rpc_server_lineup_set_default", []interface{}{int32(1001)})
	if f.st.LineupDefault != 1001 {
		t.Fatalf("玩家默认阵 = %d，应为 1001", f.st.LineupDefault)
	}
	if got := f.tm.LineupForMember(uid); got != 1001 {
		t.Fatalf("队伍阵法 = %d，应为 1001", got)
	}
	f.nextFrame(t, 1070)
	// 队长改阵会先广播队伍面板（290 成员详情 + 339 队伍信息），最后回 1069。
	var p1069 *proto.FPacket
	for i := 0; i < 8; i++ {
		fp := f.nextAnyFrame(t)
		if int(fp.PID()) == 1069 {
			p1069 = fp
			break
		}
	}
	if p1069 == nil {
		t.Fatal("未收到 1069")
	}
	args, err = proto.UnpackCall(f.cfg, 1069, p1069)
	if err != nil {
		t.Fatalf("解 1069: %v", err)
	}
	if args[0] != int32(1001) {
		t.Fatalf("1069 默认阵 = %v，应为 1001", args[0])
	}

	// 非法编号：不改状态。
	f.call(t, "rpc_server_lineup_set_default", []interface{}{int32(9999)})
	if f.st.LineupDefault != 1001 {
		t.Fatalf("非法编号仍改了默认阵 = %d", f.st.LineupDefault)
	}
}
