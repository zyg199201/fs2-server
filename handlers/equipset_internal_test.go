package handlers

import (
	equipcfg "fs2server/internal/equip"
	"testing"

	"fs2server"
)

func TestEquipsetDataHandler(t *testing.T) {
	a, cfg := newEquip2Fixture(t)
	inst, ok := fs2server.GrantEquipInstance(a.State, "GEA1101")
	if !ok {
		t.Fatal("发放装备失败")
	}
	setID := int32(0)
	if cfg, ok := equipcfg.NewEquipConfigByKey(inst.Type); ok {
		setID = cfg.SetID
	}
	if setID == 0 {
		t.Fatalf("装备 %s 没有套装 id", inst.Type)
	}

	dispatch := map[int]Handler{}
	RegisterEquipsetHandlers(dispatch, cfg)
	fi := cfg.ByName(fnServerEquipsetData)
	if fi == nil {
		t.Fatalf("rpc.cfg 缺 %s", fnServerEquipsetData)
	}
	dispatch[fi.ID].Handle(a, []interface{}{[]int32{setID}})

	pids := drainPIDs(a)
	if !hasPID(pids, 613) {
		t.Fatalf("收集查询缺 613: %v", pids)
	}
}
