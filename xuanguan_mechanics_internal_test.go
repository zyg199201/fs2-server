package fs2server

// xuanguan_mechanics_internal_test.go —— 机制数据/抽签/运行时（设计 §7）。

import "testing"

func TestXuanGuanMechanicsDataLoaded(t *testing.T) {
	f := LoadXuanGuanMechanics()
	if f == nil {
		t.Fatalf("机制数据加载失败: %v", XuanGuanMechanicsError())
	}
	if len(f.Mechanics) != 22 {
		t.Fatalf("应有 22 个机制定义，实得 %d", len(f.Mechanics))
	}
	if n := countMechanicsBatch(f, 1); n != 13 {
		t.Fatalf("第一批应有 13 个机制，实得 %d", n)
	}
	if f.Rules.StartLevel != 5 {
		t.Fatalf("起始层应为 5，实得 %d", f.Rules.StartLevel)
	}
}

func TestXuanGuanMechanicsSelection(t *testing.T) {
	for level := int32(1); level <= 4; level++ {
		if got := SelectXuanGuanMechanics(level); len(got) != 0 {
			t.Fatalf("第%d层不应有机制，实得 %d 个", level, len(got))
		}
	}
	f := LoadXuanGuanMechanics()
	for level := int32(5); level <= 100; level++ {
		got := SelectXuanGuanMechanics(level)
		want := 1
		if level%f.Rules.SecondEvery == 0 || xuanGuanMechIsBossLevel(f, level) {
			want = 2
		}
		if len(got) > want || len(got) == 0 {
			t.Fatalf("第%d层机制数量不符：want<=%d got=%d", level, want, len(got))
		}
		for i := range got {
			for j := i + 1; j < len(got); j++ {
				if got[i].Tag == got[j].Tag {
					t.Fatalf("第%d层同 tag 重复: %s/%s", level, got[i].ID, got[j].ID)
				}
				if xuanGuanMechForbidden(f, got[i].ID, got[j].ID) {
					t.Fatalf("第%d层出现禁止组合: %s/%s", level, got[i].ID, got[j].ID)
				}
			}
		}
	}
}

func TestXuanGuanMechanicsDeterministic(t *testing.T) {
	for level := int32(5); level <= 100; level++ {
		a := SelectXuanGuanMechanics(level)
		b := SelectXuanGuanMechanics(level)
		if len(a) != len(b) {
			t.Fatalf("第%d层两次抽取数量不同", level)
		}
		for i := range a {
			if a[i].ID != b[i].ID {
				t.Fatalf("第%d层两次抽取结果不同: %v vs %v", level, a, b)
			}
		}
	}
}

func TestXuanGuanMechanicsAvoidRepeat(t *testing.T) {
	for level := int32(8); level <= 100; level++ {
		cur := SelectXuanGuanMechanics(level)
		if len(cur) == 0 {
			continue
		}
		for d := int32(1); d <= 3; d++ {
			prev := SelectXuanGuanMechanics(level - d)
			if len(prev) > 0 && prev[0].ID == cur[0].ID {
				t.Fatalf("第%d层主机制 %s 与 %d 层内重复", level, cur[0].ID, d)
			}
		}
	}
}

func TestXuanGuanBattleStartInitializesRuntime(t *testing.T) {
	fs := &BattleState{
		Mode: FightModeXuanGuan, XuanGuanLevel: 10,
		Ctx: NewTurnCtx(),
		Enemies: []*FightEnemy{
			{ID: 900001, HP: 100, MaxHP: 100, Order: 13},
			{ID: 900002, HP: 100, MaxHP: 100, Order: 8},
			{ID: 900003, HP: 100, MaxHP: 100, Order: 12},
		},
		Sessions: map[uint32]*session{},
	}
	srv := &Server{}
	srv.XuanGuan().xuanGuanBattleStart(fs)
	if fs.Ctx.Mech == nil {
		t.Fatal("第10层应初始化机制运行时")
	}
	if len(fs.Ctx.Mech.defs) == 0 {
		t.Fatal("机制运行时应有抽取结果")
	}
	// 普通战斗不初始化。
	fs2 := &BattleState{Mode: FightModeNone, Ctx: NewTurnCtx(), Enemies: fs.Enemies}
	srv.XuanGuan().xuanGuanBattleStart(fs2)
	if fs2.Ctx.Mech != nil {
		t.Fatal("普通战斗不应启用机制层")
	}
}
