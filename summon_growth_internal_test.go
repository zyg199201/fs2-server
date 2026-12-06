package fs2server

import "testing"

// summon_growth_internal_test.go —— 灵兽经验分流与升级。
//
// 用户拍板的归属方式：开启万兽鼎后历练经验 100% 转移（玩家本笔为 0）。
// 类型 1 经验、类型 2 亲密（10:1）、类型 3 存灵葫。

func newGrowthState() (*PlayerState, *SummonInstance) {
	st := &PlayerState{
		UID:   100010,
		Items: map[string]uint32{"RW01130": 1, "RW01169": 1},
	}
	s := NewSummonInstance(10001001, 11011)
	st.Summons = []SummonInstance{s}
	st.FightSummonID = s.SummonID
	return st, &st.Summons[0]
}

func TestSummonGainExp(t *testing.T) {
	_, s := newGrowthState()
	need1 := SummonNextExp(1)

	// 不足一级：只累积经验。
	if left := SummonGainExp(s, need1-1); left != 0 || s.Grade != 1 || s.Exp != need1-1 {
		t.Fatalf("不足一级: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 刚好升级：扣减门槛，等级 +1。
	if left := SummonGainExp(s, 1); left != 0 || s.Grade != 2 || s.Exp != 0 {
		t.Fatalf("刚好升级: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 一次跨两级：2 级门槛 + 1。
	exp := SummonNextExp(2) + 1
	if left := SummonGainExp(s, exp); left != 0 || s.Grade != 3 || s.Exp != 1 {
		t.Fatalf("连升: left=%d grade=%d exp=%d", left, s.Grade, s.Exp)
	}
	// 跨境界：60→61 时境界变 4，属性/技能同步重算。
	s.Grade, s.Exp = 60, 0
	SummonGainExp(s, SummonNextExp(60))
	if s.Grade != 61 || s.Jingjie != 4 {
		t.Fatalf("跨境界: grade=%d jingjie=%d", s.Grade, s.Jingjie)
	}
	if s.Att != s.IniAtt+s.ZzAtt*60 {
		t.Fatalf("跨境界属性未重算: att=%d", s.Att)
	}
	// 封顶：119 → 120，剩余经验返回。
	s.Grade, s.Exp = 119, 0
	left := SummonGainExp(s, SummonNextExp(119)+100)
	if s.Grade != 120 || s.Exp != 0 || left != 100 {
		t.Fatalf("封顶: grade=%d exp=%d left=%d", s.Grade, s.Exp, left)
	}
	// 已满级：原样返回，不再累积。
	if left := SummonGainExp(s, 50); left != 50 || s.Exp != 0 {
		t.Fatalf("满级: left=%d exp=%d", left, s.Exp)
	}
}

func TestSummonTrainRouteSplits(t *testing.T) {
	// 类型 1：经验给灵兽，玩家经验由 GrantExp 侧跳过。
	st, s := newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 1
	r := SummonTrainRoute(st, SummonNextExp(1))
	if !r.Routed || !r.LevelUp || !r.ExpChanged || s.Grade != 2 {
		t.Fatalf("type1: routed=%v levelup=%v expchanged=%v grade=%d",
			r.Routed, r.LevelUp, r.ExpChanged, s.Grade)
	}

	// 类型 2：10:1 转亲密。
	st, s = newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 2
	before := s.Qinmi
	r = SummonTrainRoute(st, 105)
	if !r.Routed || s.Qinmi != before+10 || !r.GainQinmi || r.ExpChanged {
		t.Fatalf("type2: routed=%v qinmi=%d expchanged=%v", r.Routed, s.Qinmi, r.ExpChanged)
	}
	if s.Exp != 0 {
		t.Fatalf("type2 不应加经验: exp=%d", s.Exp)
	}

	// 类型 3：存灵葫。
	st, s = newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 3
	r = SummonTrainRoute(st, 777)
	if !r.Routed || st.GourdExp["RW01130"] != 777 {
		t.Fatalf("type3: routed=%v gourd=%d", r.Routed, st.GourdExp["RW01130"])
	}

	// 类型 3 无葫：作废且不报错。
	st, s = newGrowthState()
	delete(st.Items, "RW01130")
	st.TrainSummonID, st.TrainType = s.SummonID, 3
	SummonTrainRoute(st, 777)
	if st.GourdExp["RW01130"] != 0 {
		t.Fatalf("无葫不应存入: %d", st.GourdExp["RW01130"])
	}
}

func TestSummonTrainRouteFallbacks(t *testing.T) {
	// 灵兽失效：清标记，经验回退给玩家（Routed=false）。
	st, _ := newGrowthState()
	st.TrainSummonID, st.TrainType = 99999999, 1
	if r := SummonTrainRoute(st, 100); r.Routed || st.TrainSummonID != 0 {
		t.Fatalf("失效灵兽应回退: routed=%v train=%d", r.Routed, st.TrainSummonID)
	}
	// 类型非法：清标记回退。
	st, s := newGrowthState()
	st.TrainSummonID, st.TrainType = s.SummonID, 9
	if r := SummonTrainRoute(st, 100); r.Routed || st.TrainSummonID != 0 {
		t.Fatalf("非法类型应回退: routed=%v train=%d", r.Routed, st.TrainSummonID)
	}
	// 未启用：直接回退。
	st, _ = newGrowthState()
	if r := SummonTrainRoute(st, 100); r.Routed {
		t.Fatal("未启用不应接管")
	}
}

func TestStoreSummonGourdCap(t *testing.T) {
	st := &PlayerState{Items: map[string]uint32{"RW01130": 1}, GourdExp: map[string]uint64{}}
	st.GourdExp["RW01130"] = SummonGourdCap - 50
	if got := StoreSummonGourd(st, "RW01130", 100); got != 50 {
		t.Fatalf("只应存入 50，实得 %d", got)
	}
	if got := StoreSummonGourd(st, "RW01130", 1); got != 0 {
		t.Fatalf("已满不应再存，实得 %d", got)
	}
}

func TestGrantExpRoutesToSummon(t *testing.T) {
	st, s := newGrowthState()
	st.Level, st.Exp = 10, 0
	st.TrainSummonID, st.TrainType = s.SummonID, 1
	sess := &session{actor: &PlayerActor{State: st}}

	GrantExp(sess, SummonNextExp(1))
	if st.Exp != 0 || st.Level != 10 {
		t.Fatalf("玩家不应获得经验: level=%d exp=%d", st.Level, st.Exp)
	}
	if s.Grade != 2 {
		t.Fatalf("灵兽未升级: grade=%d", s.Grade)
	}

	// 回退路径：灵兽失效后玩家照常获得经验。
	st.TrainSummonID = 99999999
	GrantExp(sess, 100)
	if st.Exp != 100 {
		t.Fatalf("回退后玩家应获得经验: exp=%d", st.Exp)
	}
}
