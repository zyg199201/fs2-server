package fs2server

// home_scan_internal_test.go —— 在线补偿扫描只推已完成项且幂等。

import (
	"encoding/binary"
	"fs2server/internal/assets"
	proto "fs2server/internal/protocol"
	"testing"
	"time"
)

func scanPIDs(a *PlayerActor) []uint32 {
	out := make([]uint32, 0, len(a.Out))
	for len(a.Out) > 0 {
		raw := <-a.Out
		if len(raw) < 4 {
			continue
		}
		out = append(out, binary.LittleEndian.Uint32(raw))
	}
	return out
}

func scanContains(pids []uint32, pid uint32) bool {
	for _, p := range pids {
		if p == pid {
			return true
		}
	}
	return false
}

func TestHomeScanPushFinishedBuild(t *testing.T) {
	raw, err := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	if err != nil {
		t.Fatal(err)
	}
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}

	st := newHomeTestState()
	now := time.Now().Unix()
	if _, _, errMsg := st.HomePlace("B011", 1, 10, 20, 0, now); errMsg != "" {
		t.Fatalf("放置失败: %s", errMsg)
	}
	forceTaskDone(st, HomeTaskBuild)

	a := &PlayerActor{UID: st.UID, State: st, Out: make(chan []byte, 64), In: make(chan Msg, 4)}
	HomeScanMsg{Cfg: cfg}.Apply(st, a)
	pids := scanPIDs(a)
	for _, want := range []uint32{1151, 1180, 1165, 1166} {
		if !scanContains(pids, want) {
			t.Fatalf("扫描推送缺少 %d，实际=%v", want, pids)
		}
	}

	// 再扫一次：无变化不应再发包。
	HomeScanMsg{Cfg: cfg}.Apply(st, a)
	if again := scanPIDs(a); len(again) != 0 {
		t.Fatalf("无变化扫描不应发包，实际=%v", again)
	}
}

func TestHomeScanNoChangeNoPacket(t *testing.T) {
	raw, _ := assets.EmbedAll.ReadFile("embed/rpc.cfg")
	cfg, err := proto.LoadRpcCfg(raw)
	if err != nil {
		t.Fatal(err)
	}
	st := newHomeTestState()
	a := &PlayerActor{UID: st.UID, State: st, Out: make(chan []byte, 16), In: make(chan Msg, 4)}
	HomeScanMsg{Cfg: cfg}.Apply(st, a)
	if pids := scanPIDs(a); len(pids) != 0 {
		t.Fatalf("新家园扫描不应发包，实际=%v", pids)
	}
}

// TestHomeScanResearchRowsTickDomain 扫描器下发的 1176 必须与进入家园时同构：
// pass_tick=已过秒、finish_tick=总秒。曾实现为 pass=StartAt / finish=FinishAt，
// 倒计时文本会显示整个周期时长（而非剩余），且 unix 秒会 2038 溢出。
func TestHomeScanResearchRowsTickDomain(t *testing.T) {
	st := newHomeTestState()
	const start int64 = 1_700_000_000
	const total int64 = 7200
	st.Home.Tasks = []HomeTask{{
		Kind: HomeTaskResearch, BuildingID: 7, BuildingType: "B011",
		Research: "S001", StartAt: start, FinishAt: start + total,
	}}
	now := start + 1800

	rows := homeScanResearchRows(st, now)
	if len(rows) != 1 {
		t.Fatalf("行数=%d want 1", len(rows))
	}
	row := rows[0].(map[string]interface{})
	if pass := row["pass_tick"].(int32); pass != 1800 {
		t.Errorf("pass_tick=%d want 1800（已过秒）", pass)
	}
	if finish := row["finish_tick"].(int32); finish != 7200 {
		t.Errorf("finish_tick=%d want 7200（总秒）", finish)
	}
}
