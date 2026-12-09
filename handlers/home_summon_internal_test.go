package handlers

// home_summon_internal_test.go —— 灵兽训练室协议（2026-12-09）。

import (
	"testing"

	"fs2server"
)

func TestHomeSummonTrainDialogs(t *testing.T) {
	f := newHomeFixture(t)
	f.st.Home.Lingqi = 100
	s := fs2server.NewSummonInstance(201, 101)
	f.st.Summons = []fs2server.SummonInstance{s}
	f.st.Home.Buildings = append(f.st.Home.Buildings,
		fs2server.HomeBuilding{ID: 9, Type: "B071", ZoneID: 2, State: 0})

	// 点击训练室 → 1174 打开面板。
	pids := f.invoke(t, "rpc_server_click_building", []interface{}{int32(9)})
	if countBagPID(pids, 1174) != 1 {
		t.Fatalf("点击灵兽训练室应回 1174，实际=%v", pids)
	}

	// 开始训练 → 1174 + 1176（进度）+ 403（灵兽经验）。
	pids = f.invoke(t, "rpc_server_home_dlg_summon_xiulian_opt", []interface{}{int32(9), int32(201), int32(1)})
	for _, want := range []uint32{1174, 1176, 403} {
		if countBagPID(pids, want) == 0 {
			t.Fatalf("开始训练缺少 %d，实际=%v", want, pids)
		}
	}
	if f.st.HomeSummonTrainTask(9) == nil {
		t.Fatal("开始训练后没有任务")
	}

	// 停止训练 → 1174 + 1176。
	pids = f.invoke(t, "rpc_server_home_dlg_stop_summon_xiulian_opt", []interface{}{int32(9)})
	for _, want := range []uint32{1174, 1176} {
		if countBagPID(pids, want) == 0 {
			t.Fatalf("停止训练缺少 %d，实际=%v", want, pids)
		}
	}
	if f.st.HomeSummonTrainTask(9) != nil {
		t.Fatal("停止后仍有训练任务")
	}
}
