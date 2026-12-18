package handlers

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"fs2server"
	"fs2server/internal/protocol"
)

func loadRankCfg(t *testing.T) *proto.RpcConfig {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "internal", "assets", "embed", "rpc.cfg"))
	if err != nil {
		t.Fatalf("读 embed/rpc.cfg: %v", err)
	}
	cfg, err := proto.LoadRpcCfg(b)
	if err != nil {
		t.Fatalf("LoadRpcCfg: %v", err)
	}
	return cfg
}

func rankC2SValues(mode rankParseMode) []interface{} {
	switch mode {
	case rankParseVersionPage:
		return []interface{}{int32(7), int32(1)}
	case rankParseVersionSchoolPage:
		return []interface{}{int32(7), int32(1), int32(1)}
	case rankParseVersionJingjiePage:
		return []interface{}{int32(7), int32(2), int32(1)}
	case rankParseVersionKindPage:
		return []interface{}{int32(7), int32(14), int32(1)}
	case rankParseJingjieVersionPage:
		return []interface{}{int32(2), int32(7), int32(1)}
	case rankParseFabaoTypeVersionPage:
		return []interface{}{int32(1), int32(7), int32(1)}
	case rankParseShajie:
		return []interface{}{int32(7), int32(1), int32(2), int32(1)}
	case rankParseGroupTypeVersionPage:
		return []interface{}{"kaiguang", int32(1), int32(7), int32(1)}
	}
	return nil
}

func TestRankingProtocolsRegistered(t *testing.T) {
	cfg := loadRankCfg(t)
	svc := fs2server.NewRankingService(filepath.Join(t.TempDir(), "players"))
	dispatch := map[int]Handler{}
	RegisterRankingHandlers(dispatch, cfg, svc)

	if sf := cfg.ByName("rpc_server_rank_personal"); sf == nil {
		t.Fatal("rpc.cfg 缺 rpc_server_rank_personal")
	} else if dispatch[sf.ID] == nil {
		t.Fatal("913 未注册")
	}
	for _, spec := range rankPageSpecs {
		sf := cfg.ByName(spec.Server)
		if sf == nil {
			t.Fatalf("rpc.cfg 缺 %s", spec.Server)
		}
		if dispatch[sf.ID] == nil {
			t.Errorf("%s(%d) 未注册", spec.Server, sf.ID)
		}
	}
	if got := len(dispatch); got != len(rankPageSpecs)+1 {
		t.Errorf("handler 数=%d, want %d", got, len(rankPageSpecs)+1)
	}
}

// TestRankingPageProtocols 逐条走 PackCall(C2S) → UnpackCall → Handle → 解 S2C，
// 校验参数顺序与 wire 参数个数。
func TestRankingPageProtocols(t *testing.T) {
	cfg := loadRankCfg(t)
	dir := filepath.Join(t.TempDir(), "players")
	svc := fs2server.NewRankingService(dir)
	if err := fs2server.SavePlayer(dir, 1, &fs2server.PlayerState{UID: 1, Name: "A", Level: 10}); err != nil {
		t.Fatal(err)
	}
	dispatch := map[int]Handler{}
	RegisterRankingHandlers(dispatch, cfg, svc)

	for _, spec := range rankPageSpecs {
		sf := cfg.ByName(spec.Server)
		cf := cfg.ByName(spec.Client)
		if sf == nil || cf == nil {
			t.Fatalf("缺协议 %s/%s", spec.Server, spec.Client)
		}
		h := dispatch[sf.ID]
		if h == nil {
			t.Fatalf("%s 未注册", spec.Server)
		}

		c2s, err := proto.PackCall(cfg, sf.ID, rankC2SValues(spec.Parse))
		if err != nil {
			t.Fatalf("%s C2S 打包: %v", spec.Server, err)
		}
		args, err := proto.UnpackCall(cfg, sf.ID, c2s)
		if err != nil {
			t.Fatalf("%s C2S 解包: %v", spec.Server, err)
		}

		a := &fs2server.PlayerActor{
			UID:   1,
			State: &fs2server.PlayerState{UID: 1, Name: "A", Level: 10},
			Out:   make(chan []byte, 4),
		}
		h.Handle(a, args)

		var raw []byte
		select {
		case raw = <-a.Out:
		default:
			t.Fatalf("%s 未回包", spec.Server)
		}
		pak, err := proto.ParseFPacket(raw)
		if err != nil {
			t.Fatalf("%s S2C 帧解析: %v", spec.Server, err)
		}
		got, err := proto.UnpackCall(cfg, cf.ID, pak)
		if err != nil {
			t.Fatalf("%s S2C 解包: %v", spec.Client, err)
		}
		wantLen := len(cf.ArgList) - 2
		if len(got) != wantLen {
			t.Fatalf("%s S2C 参数=%d, want %d", spec.Client, len(got), wantLen)
		}
		checkRankResp(t, spec, got)
	}
}

func checkRankResp(t *testing.T, spec rankPageSpec, got []interface{}) {
	t.Helper()
	rowsIdx := len(got) - 1
	rows, ok := got[rowsIdx].([]interface{})
	if !ok {
		t.Fatalf("%s rows 类型=%T", spec.Client, got[rowsIdx])
	}
	switch spec.Resp {
	case rankRespVersionPage:
		if got[0] != int32(7) || got[1] != int32(1) {
			t.Errorf("%s version/page=%v/%v", spec.Client, got[0], got[1])
		}
	case rankRespVersionSchoolPage:
		if got[0] != int32(7) || got[1] != int32(1) {
			t.Errorf("%s version/school=%v/%v", spec.Client, got[0], got[1])
		}
	case rankRespVersionJingjiePage:
		if got[0] != int32(7) {
			t.Errorf("%s version=%v", spec.Client, got[0])
		}
	case rankRespJingjieVersionPage:
		if got[0] != int32(2) || got[1] != int32(7) {
			t.Errorf("%s jingjie/version=%v/%v", spec.Client, got[0], got[1])
		}
	case rankRespFabao:
		if got[0] != int32(1) || got[1] != int32(7) {
			t.Errorf("%s type/version=%v/%v", spec.Client, got[0], got[1])
		}
	case rankRespShajie:
		if got[0] != int32(7) || got[1] != int32(1) || got[2] != int32(2) || got[3] != int32(1) {
			t.Errorf("%s 杀劫回显=%v", spec.Client, got[:4])
		}
	case rankRespGroupType:
		if got[0] != int32(7) || got[1] != int32(1) || got[3] != "kaiguang" || got[4] != int32(1) {
			t.Errorf("%s 跨服回显=%v", spec.Client, got[:5])
		}
	}
	// 有真实数据源的等级总榜/灵兽总榜应至少 1 行；其余本次断言结构即可。
	if spec.Typ == fs2server.RankTypeGradeAll && len(rows) != 1 {
		t.Errorf("等级总榜 rows=%d, want 1", len(rows))
	}
}

func TestSummonAllProtocol(t *testing.T) {
	cfg := loadRankCfg(t)
	if cfg.ByName("rpc_server_rank_user_summon_page") == nil {
		t.Fatal("rpc.cfg 缺 1900")
	}
	if cfg.ByName("rpc_client_rank_user_summon_page") == nil {
		t.Fatal("rpc.cfg 缺 1901")
	}

	dir := filepath.Join(t.TempDir(), "players")
	svc := fs2server.NewRankingService(dir)
	st := &fs2server.PlayerState{
		UID:  1,
		Name: "A",
		SummonState: fs2server.SummonState{Summons: []fs2server.SummonInstance{
			{SummonID: 11, TypeID: 11012, Grade: 10, Grow: 2, Att: 100},
		}},
	}
	if err := fs2server.SavePlayer(dir, 1, st); err != nil {
		t.Fatal(err)
	}
	dispatch := map[int]Handler{}
	RegisterRankingHandlers(dispatch, cfg, svc)

	sf := cfg.ByName("rpc_server_rank_user_summon_page")
	c2s, err := proto.PackCall(cfg, sf.ID, []interface{}{int32(3), int32(1)})
	if err != nil {
		t.Fatal(err)
	}
	args, err := proto.UnpackCall(cfg, sf.ID, c2s)
	if err != nil {
		t.Fatal(err)
	}
	a := &fs2server.PlayerActor{UID: 1, State: st, Out: make(chan []byte, 4)}
	dispatch[sf.ID].Handle(a, args)

	raw := <-a.Out
	pak, err := proto.ParseFPacket(raw)
	if err != nil {
		t.Fatal(err)
	}
	cf := cfg.ByName("rpc_client_rank_user_summon_page")
	got, err := proto.UnpackCall(cfg, cf.ID, pak)
	if err != nil {
		t.Fatalf("1901 解包: %v", err)
	}
	// wire = version, page, total_page, rows
	if len(got) != 4 || got[0] != int32(3) || got[1] != int32(1) || got[2] != int32(1) {
		t.Fatalf("1901 包=%v", got)
	}
	rows, _ := got[3].([]interface{})
	if len(rows) != 1 {
		t.Fatalf("灵兽总榜 rows=%d, want 1", len(rows))
	}
	row, _ := rows[0].(map[string]interface{})
	for _, field := range []string{"rank", "mod_rank", "owner_name", "type", "score", "uid", "summon_id", "grow"} {
		if _, ok := row[field]; !ok {
			t.Errorf("rank_summon_t 缺字段 %s", field)
		}
	}
	if fmt.Sprint(row["owner_name"]) != "A" || row["type"] != int32(11012) {
		t.Errorf("灵兽总榜行=%v", row)
	}
}
