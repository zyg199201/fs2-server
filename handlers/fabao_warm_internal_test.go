package handlers

// fabao_warm_internal_test.go —— 家园法宝温养炉协议（2026-12-09）。

import (
	"testing"

	"fs2server"
)

func TestHomeFabaoWarmDialogs(t *testing.T) {
	f := newHomeFixture(t)
	f.st.Home.Lingqi = 100
	fb := fs2server.NewFabaoInstance(101)
	fb.FabaoID, fb.Pos = 101, 1
	f.st.FabaoList = []fs2server.FabaoInstance{fb}
	f.st.Home.Buildings = append(f.st.Home.Buildings,
		fs2server.HomeBuilding{ID: 7, Type: "B051", ZoneID: 1, State: 0})

	// 点击温养炉 → 1171 打开面板。
	pids := f.invoke(t, "rpc_server_click_building", []interface{}{int32(7)})
	if countBagPID(pids, 1171) != 1 {
		t.Fatalf("点击温养炉应回 1171，实际=%v", pids)
	}

	// 开始温养 → 1176 进度 + 1099 法宝属性 + 1171 面板刷新。
	pids = f.invoke(t, "rpc_server_home_dlg_fabao_xiulian_opt", []interface{}{int32(7), int32(101)})
	for _, want := range []uint32{1176, 1099, 1171} {
		if countBagPID(pids, want) == 0 {
			t.Fatalf("开始温养缺少 %d，实际=%v", want, pids)
		}
	}
	if f.st.HomeFabaoWarmTask(7) == nil {
		t.Fatal("开始温养后没有任务")
	}

	// 停止温养 → 1176 + 1171。
	pids = f.invoke(t, "rpc_server_home_dlg_stop_fabao_xiulian_opt", []interface{}{int32(7)})
	for _, want := range []uint32{1176, 1171} {
		if countBagPID(pids, want) == 0 {
			t.Fatalf("停止温养缺少 %d，实际=%v", want, pids)
		}
	}
	if f.st.HomeFabaoWarmTask(7) != nil {
		t.Fatal("停止后仍有温养任务")
	}
}
