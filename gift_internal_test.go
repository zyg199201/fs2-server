package fs2server

import (
	fabaocfg "fs2server/internal/fabao"
	worldcfg "fs2server/internal/world"
	"testing"
)

// gift_internal_test.go —— 法宝/飞行器配置加载与一次性补发的守卫测试。

func TestFabaoConfigLoad(t *testing.T) {
	cfgs := fabaocfg.FabaoConfigs()
	if len(cfgs) != 10 {
		t.Fatalf("法宝配置数量=%d want=10", len(cfgs))
	}
	if cfgs[0].TypeID != 101 || cfgs[0].Name == "" {
		t.Fatalf("首件法宝配置异常: %+v", cfgs[0])
	}
	seen := map[uint32]bool{}
	for _, c := range cfgs {
		if c.TypeID == 0 || c.Name == "" {
			t.Errorf("法宝配置缺字段: %+v", c)
		}
		if seen[c.TypeID] {
			t.Errorf("法宝配置 id 重复: %d", c.TypeID)
		}
		seen[c.TypeID] = true
	}
}

func TestFlyConfigLoad(t *testing.T) {
	cfgs := worldcfg.FlyItemConfigs()
	if len(cfgs) != 32 {
		t.Fatalf("飞行器配置数量=%d want=32", len(cfgs))
	}
	for _, c := range cfgs {
		if c.Type == "" || c.FlyToolID <= 0 || c.Name == "" {
			t.Errorf("飞行器配置缺字段: %+v", c)
		}
		if c.Speed <= 0 {
			t.Errorf("飞行器 %s 速度非法: %d", c.Type, c.Speed)
		}
	}
	if cfgs[0].Type != "FX00001" || cfgs[0].FlyToolID != 33001 {
		t.Fatalf("首个飞行器=(%s,%d) want=(FX00001,33001)", cfgs[0].Type, cfgs[0].FlyToolID)
	}
}

// TestEnsureFabaoGrantFirstLogin 老档首次登录：Normalize 已给 1 件默认法宝，
// 补发后应为 10 件、默认第 1 件参战、标记置 true。
func TestEnsureFabaoGrantFirstLogin(t *testing.T) {
	st := &PlayerState{UID: 9001, Level: 60}
	st.Normalize()

	if !EnsureFabaoGrant(st) {
		t.Fatal("首次补发应返回 true（需要落盘）")
	}
	if len(st.FabaoList) != 10 {
		t.Fatalf("补发后法宝数量=%d want=10", len(st.FabaoList))
	}
	if st.FightFabaoID == 0 {
		t.Fatal("FightFabaoID 应为默认第 1 件")
	}
	if !st.FabaoGiftDone {
		t.Fatal("FabaoGiftDone 应为 true")
	}

	ids := map[uint32]bool{}
	pos := map[int32]bool{}
	for _, f := range st.FabaoList {
		if ids[f.FabaoID] {
			t.Errorf("FabaoID 重复: %d", f.FabaoID)
		}
		if pos[f.Pos] {
			t.Errorf("Pos 重复: %d", f.Pos)
		}
		ids[f.FabaoID], pos[f.Pos] = true, true
		if f.Name == "" || f.Props == nil || f.Fazhen == nil {
			t.Errorf("法宝实例缺初始化字段: %+v", f)
		}
	}
}

func TestEnsureFabaoGrantIdempotent(t *testing.T) {
	st := &PlayerState{UID: 9002}
	st.Normalize()
	EnsureFabaoGrant(st)
	if EnsureFabaoGrant(st) {
		t.Fatal("重复调用不应再变更")
	}
	if len(st.FabaoList) != 10 {
		t.Fatalf("重复调用后数量=%d want=10", len(st.FabaoList))
	}
}

func TestEnsureFlyGrantFirstLogin(t *testing.T) {
	st := &PlayerState{UID: 9003}
	st.Normalize()

	if !EnsureFlyGrant(st) {
		t.Fatal("首次补发应返回 true（需要落盘）")
	}
	if len(st.FlyTools) != 32 {
		t.Fatalf("补发后飞行器数量=%d want=32", len(st.FlyTools))
	}
	if st.CurFlyTool == "" {
		t.Fatal("CurFlyTool 应默认第一件")
	}
	if !st.FlyGiftDone {
		t.Fatal("FlyGiftDone 应为 true")
	}
}

func TestEnsureFlyGrantIdempotent(t *testing.T) {
	st := &PlayerState{UID: 9004}
	st.Normalize()
	EnsureFlyGrant(st)
	if EnsureFlyGrant(st) {
		t.Fatal("重复调用不应再变更")
	}
	if len(st.FlyTools) != 32 {
		t.Fatalf("重复调用后数量=%d want=32", len(st.FlyTools))
	}
}

// TestNewRoleNoGift 新建角色（建号即置 GiftDone）不享受补发。
func TestNewRoleNoGift(t *testing.T) {
	st := &PlayerState{UID: 9005, FabaoState: FabaoState{FabaoGiftDone: true}, FlyState: FlyState{FlyGiftDone: true}}
	st.Normalize()
	if EnsureFabaoGrant(st) || EnsureFlyGrant(st) {
		t.Fatal("已置 GiftDone 的角色不应补发")
	}
	if len(st.FlyTools) != 0 {
		t.Fatalf("新角色飞行器=%d want=0", len(st.FlyTools))
	}
}
