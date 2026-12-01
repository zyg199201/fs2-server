package fs2server

import (
	"testing"
	"time"
)

// fightplan_internal_test.go —— CastPlan/TurnCtx 单位登记白盒测试（M4/Task 2.1）。
// 设计 §4.1/§4.3：参战单位在 62 添加战士时登记类型，skillHandler 按单位类型路由。

// 62 添加战士后单位表登记正确：玩家=UnitHero、怪=UnitEnemy，未知 id 查不到。
func TestFightPlanUnitRegistration(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	srv.StartFight(sess, true)
	drainFrames(ch, 50*time.Millisecond)

	ctx := sess.battle.Ctx
	if ctx == nil {
		t.Fatal("StartFight 应构造 TurnCtx（单位表）")
	}
	if ut, ok := ctx.UnitType(100002); !ok || ut != UnitHero {
		t.Fatalf("玩家 100002 应登记为 UnitHero，实得 (%v,%v)", ut, ok)
	}
	if ut, ok := ctx.UnitType(zhanmoFighterID); !ok || ut != UnitEnemy {
		t.Fatalf("怪 %d 应登记为 UnitEnemy，实得 (%v,%v)", zhanmoFighterID, ut, ok)
	}
	if _, ok := ctx.UnitType(12345); ok {
		t.Fatal("未登记 id 不应查到类型")
	}

	// 普通战斗：6 只怪全部登记为 UnitEnemy
	srv2 := NewServer(nil)
	srv2.DisableNPCPush = true
	sess2, ch2 := fightSession(t, srv2)
	srv2.StartFight(sess2, false)
	drainFrames(ch2, 50*time.Millisecond)
	for _, e := range sess2.battle.Enemies {
		if ut, ok := sess2.battle.Ctx.UnitType(e.ID); !ok || ut != UnitEnemy {
			t.Fatalf("怪 %d 应登记为 UnitEnemy，实得 (%v,%v)", e.ID, ut, ok)
		}
	}
}

// 64 添加法宝登记接口：法宝单位登记为 UnitFabao（64 接线属 M5，先留接口）。
func TestFightPlanFabaoRegister(t *testing.T) {
	ctx := NewTurnCtx(1)
	ctx.Register(888001, UnitFabao)
	ctx.Register(888002, UnitSummon)
	if ut, ok := ctx.UnitType(888001); !ok || ut != UnitFabao {
		t.Fatalf("法宝 888001 应登记为 UnitFabao，实得 (%v,%v)", ut, ok)
	}
	if ut, ok := ctx.UnitType(888002); !ok || ut != UnitSummon {
		t.Fatalf("灵兽 888002 应登记为 UnitSummon，实得 (%v,%v)", ut, ok)
	}
}

// Flags 控制标记存取：Set/Has/Clear（T4.1/T4.6 消费，如"本回合不可操作"）。
func TestFightPlanFlags(t *testing.T) {
	ctx := NewTurnCtx(1)
	if ctx.HasFlag(100002, "noact") {
		t.Fatal("未设置前 HasFlag 应为 false")
	}
	ctx.SetFlag(100002, "noact")
	if !ctx.HasFlag(100002, "noact") {
		t.Fatal("SetFlag 后 HasFlag 应为 true")
	}
	if ctx.HasFlag(299999, "noact") {
		t.Fatal("不同单位的标记不应串")
	}
	ctx.ClearFlag(100002, "noact")
	if ctx.HasFlag(100002, "noact") {
		t.Fatal("ClearFlag 后 HasFlag 应为 false")
	}
}

// Linger 注册口：dot 登记与移除（跳伤结算是 T4.6，这里只验存取）。
func TestFightPlanLingers(t *testing.T) {
	ctx := NewTurnCtx(2)
	if len(ctx.Lingers) != 0 {
		t.Fatalf("初始 Lingers 应为空，实得 %d", len(ctx.Lingers))
	}
	ctx.AddLinger(LingerTick{Target: 299999, Key: "poison", Formula: "iAttack*2", Rounds: 3})
	ctx.AddLinger(LingerTick{Target: 100002, Key: "burn", Formula: "iAttack", Rounds: 2})
	if len(ctx.Lingers) != 2 {
		t.Fatalf("AddLinger 后应有 2 条，实得 %d", len(ctx.Lingers))
	}
	if ctx.Lingers[0].Target != 299999 || ctx.Lingers[0].Rounds != 3 {
		t.Fatalf("Linger 内容不符: %+v", ctx.Lingers[0])
	}
	ctx.RemoveLinger(299999, "poison")
	if len(ctx.Lingers) != 1 || ctx.Lingers[0].Key != "burn" {
		t.Fatalf("RemoveLinger 后应只剩 burn: %+v", ctx.Lingers)
	}
}
