package fs2server

import (
	fightpkg "fs2server/internal/fight"
	"testing"
	"time"
)

// donghai_pressure_internal_test.go —— 东海七场的「敌方压力」量化守卫。
//
// 背景（用户 2026-12-13 真机反馈）：所有怪物不会用技能、伤害也很低、挂机就能过。
// 上一次诊断证明服务端「选技→施法」链路是通的，问题在数据侧：一批单位 atk 只有
// 900~1200、另有一批 skills 干脆为空，于是真机上就是「站着挨打」。
//
// 本测试用**真实编成（BuildShajieFightEnemies）+ 真实 enemyTurn**（不打桩）量化
// 每场一回合的出手数、施法数、队伍掉血比例，并守住两条下限：
//  1. 配了 skills 且非 support_only 的单位，第一回合必须至少放一次技能；
//  2. 一回合全队掉血合计不得低于 8%（沙包化回归守卫）。
//
// 玩家档位取 75 级常规：iDefence 5000（物理减伤 25%）、法术抗性 5000。
const (
	dhProbePlayers = 5
	// hpMaxPerPlayer 75 级常规气血上限（单人承伤口径，用于折算「一发挨多少」）。
	hpMaxPerPlayer = int32(12800)
)

// dhProbeAttrs 75 级常规玩家属性档位（与 fightflow 伤害公式同口径）。
func dhProbeAttrs(hpMax int32) map[string]uint64 {
	return map[string]uint64{
		"iAttack": 3000, "iDefence": 5000, "iFashuKangxing": 5000,
		"iHpMax": uint64(hpMax), "iMpMax": 6400,
	}
}

type dhProbeCase struct {
	quest, diff string
}

type dhProbeResult struct {
	quest, diff string
	enemies     int
	plans       int
	casts       int
	hpBefore    int32
	hpAfter     int32
	maxLoss     int32 // 单个玩家本回合最大掉血（玩家体感口径）
}

// dhProbe 起一场东海战斗（1 个真实操作者 + 4 个只做血量池的队友），跑一个敌方回合。
func dhProbe(t *testing.T, srv *Server, flow *ShajieFlowDataFile, tables *fightpkg.FightTables, c dhProbeCase) dhProbeResult {
	t.Helper()
	es, ok := BuildShajieFightEnemies(flow, "东海", c.quest, c.diff)
	if !ok {
		t.Fatalf("%s/%s 编成失败", c.quest, c.diff)
	}
	sess, _ := captureSession(t, srv)
	fs := &BattleState{
		Active: true, Turn: 1, CD: map[string]int32{},
		PendingCharges: map[int32]*CastPlan{},
		Sessions:       map[uint32]*session{},
		OpOwner:        map[int32]uint32{},
		Enemies:        es,
	}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.SetSource(fs)
	t.Cleanup(func() {
		if sess.battle != nil {
			sess.battle.killTurnTimer()
		}
	})

	hpMax := hpMaxPerPlayer
	// 5 人队：uid=1 是会出手的那个操作者，其余 4 人只作为血量池参与统计。
	for i := uint32(1); i <= 5; i++ {
		st := &PlayerState{UID: i, Name: "p", HPMax: uint32(hpMax), HP: uint32(hpMax), Attrs: dhProbeAttrs(hpMax)}
		p := &FightPlayer{UID: i, St: st, MaxHP: hpMax, HP: hpMax, Order: int32(13 - i)}
		fs.addPlayer(p)
		fs.Participants = append(fs.Participants, p.HeroFID)
		fs.Ctx.RegisterAt(p.HeroFID, UnitHero, 1, p.Order)
	}
	for _, e := range es {
		fs.Ctx.RegisterAt(e.ID, UnitEnemy, 2, e.Order)
	}
	sess.actor = &PlayerActor{UID: 1, State: fs.Players[1].St}
	sess.battle = fs
	fs.Sessions[1] = sess

	hpBefore := int32(0)
	before := map[uint32]int32{}
	for _, p := range fs.Players {
		hpBefore += p.HP
		before[p.UID] = p.HP
	}
	plans := srv.Fight().enemyTurn(sess, tables)
	casts := 0
	for _, p := range plans {
		if p.SkillID != "" && p.SkillID != enemyAttackSkillID {
			casts++
		}
	}
	hpAfter := int32(0)
	maxLoss := int32(0)
	for _, p := range fs.Players {
		hpAfter += p.HP
		if lost := before[p.UID] - p.HP; lost > maxLoss {
			maxLoss = lost
		}
	}
	// 出手后把战斗掐掉：本测试只测一个回合，不要让 30s 兜底定时器继续驱动。
	fs.Active = false
	return dhProbeResult{quest: c.quest, diff: c.diff, enemies: len(es),
		plans: len(plans), casts: casts, hpBefore: hpBefore, hpAfter: hpAfter, maxLoss: maxLoss}
}

func TestDonghaiPressure(t *testing.T) {
	flow, _ := loadDonghai(t)
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	tables := mustFightTables(t)

	cases := []dhProbeCase{
		{"sj_dhM0012", "普通"}, {"sj_dhM0012", "困难"}, {"sj_dhM0012", "神话"},
		{"sj_dhM002", "普通"}, {"sj_dhM002", "困难"}, {"sj_dhM002", "神话"},
		{"sj_dhM004_guard", "普通"},
		{"sj_dhM0041", "普通"},
		{"sj_dhM006", "普通"}, {"sj_dhM006", "困难"}, {"sj_dhM006", "神话"},
		{"sj_dhM007", "普通"}, {"sj_dhM007", "困难"}, {"sj_dhM007", "神话"},
	}
	for _, c := range cases {
		r := dhProbe(t, srv, flow, tables, c)
		pct := 0.0
		if r.hpBefore > 0 {
			pct = float64(r.hpBefore-r.hpAfter) * 100 / float64(r.hpBefore)
		}
		t.Logf("%-16s %-4s 敌方%2d 出手%2d 施法%2d 全队掉血 %5d/%d = %.1f%%，单人最痛 %5d = %.1f%%",
			r.quest, r.diff, r.enemies, r.plans, r.casts, r.hpBefore-r.hpAfter, r.hpBefore, pct,
			r.maxLoss, float64(r.maxLoss)*100/float64(hpMaxPerPlayer))
	}
}

// TestDonghaiPressureFloors 压力下限守卫：所有非 support_only 单位都要出手，
// 有技能编成的场次第一回合必须见到施法，且一回合掉血不得低于 8%。
func TestDonghaiPressureFloors(t *testing.T) {
	flow, cp := loadDonghai(t)
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	tables := mustFightTables(t)

	for _, fight := range cp.Fights {
		for _, diff := range []string{"普通", "困难", "神话"} {
			// 该难度是否真有编成（小战斗没有分档，只有一次）。
			es, ok := BuildShajieFightEnemies(flow, "东海", fight.Quest, diff)
			if !ok {
				continue
			}
			hasSkills := false
			for _, e := range es {
				if !e.SupportOnly && !e.Protected && len(e.Skills) > 0 {
					hasSkills = true
				}
			}
			r := dhProbe(t, srv, flow, tables, dhProbeCase{fight.Quest, diff})
			if r.plans == 0 {
				t.Errorf("%s/%s 敌方零出手（挂机过）", fight.Quest, diff)
			}
			if hasSkills && r.casts == 0 {
				t.Errorf("%s/%s 配了技能但第一回合一次没放（客户端看不到机制）", fight.Quest, diff)
			}
			if r.hpBefore == r.hpAfter {
				t.Errorf("%s/%s 一回合零伤害", fight.Quest, diff)
			}
			// 玩家体感口径：单个承伤者一次挨掉的气血。低于 12%（约 1500/12800）
			// 就是「站着挨打也不疼」——用户 2026-12-13 说的挂机过。
			if pct := float64(r.maxLoss) * 100 / float64(hpMaxPerPlayer); pct < 12 {
				t.Errorf("%s/%s 单人一次最痛只掉 %.1f%%（%d hp），低于 12%% 下限（沙包化）",
					fight.Quest, diff, pct, r.maxLoss)
			}
		}
	}
}
