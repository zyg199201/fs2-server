package fs2server

import (
	fightpkg "fs2server/internal/fight"
	"testing"
	"time"
)

// donghai_skill_probe_internal_test.go —— 东海敌方技能「能不能打出伤害」的守卫。
//
// 2026-12-13 真机反馈「怪物不会用技能、伤害也很低」。实测发现 skills_data 里有一大
// 批技能在**敌人当施法者**时伤害恒为 0（纯控制/纯减益/公式缺项）：
//   1420104 冰封术 / 1610503 水击三千 / 1120403 黑云压境 / 1420403 伤寒 /
//   1420404 伤寒 / 1420803 凌梦 / 1520504 金刚指 / 1430802 后羿射日
// 只配这些技能的怪会「动作播了、队伍一滴血不掉」，真机体感就是「不会用技能」。
// 所以东海每个会出手的单位必须至少配一个实测有伤害的技能。

// donghaiDamagingEnemySkills 实测在敌方侧能造成伤害的技能（atk3000 单回合最大伤害）：
// 1110104 战击 3886 / 1610904 无为 3681 / 1110204 剑荡四方 2331 /
// 1310104 蝎子蛊 1841 / 1310403 钻心蛊 1571 / 1330503 十字斩 613。
var donghaiDamagingEnemySkills = map[string]bool{
	"1110104": true, "1610904": true, "1110204": true,
	"1310104": true, "1310403": true, "1330503": true,
}

// TestDonghaiUnitsHaveDamagingSkill 静态守卫：东海七场（含阶段增援）里每个会出手
// 且配了技能的单位，至少要命中一个「打得疼」的技能。
func TestDonghaiUnitsHaveDamagingSkill(t *testing.T) {
	_, cp := loadDonghai(t)
	check := func(quest string, u ShajieFlowUnit) {
		if u.SupportOnly || u.Role == ShajieUnitProtected || len(u.Skills) == 0 {
			return
		}
		for _, sid := range u.Skills {
			if donghaiDamagingEnemySkills[sid] {
				return
			}
		}
		t.Errorf("%s/%s 的技能全是不出伤害的：%v（真机表现为「放了技能没伤害」）",
			quest, u.Name, u.Skills)
	}
	for _, fight := range cp.Fights {
		for _, u := range fight.Units {
			check(fight.Quest, u)
		}
		for _, ph := range fight.Phases {
			for _, u := range ph.Spawn {
				check(fight.Quest, u)
			}
		}
	}
}

// probeEnemySkillOnce 让一只标准敌人（atk=3000）对单个 75 级玩家施放一个技能，
// 返回本回合掉血与施法次数。仅供诊断用（TestProbeEnemySkillDamage 手动开启）。
func probeEnemySkillOnce(t *testing.T, srv *Server, tables *fightpkg.FightTables, sid string, atk int32) (int32, int) {
	t.Helper()
	sess, _ := captureSession(t, srv)
	hpMax := hpMaxPerPlayer
	st := &PlayerState{UID: 1, Name: "p", HPMax: uint32(hpMax), HP: uint32(hpMax), Attrs: dhProbeAttrs(hpMax)}
	p := &FightPlayer{UID: 1, St: st, MaxHP: hpMax, HP: hpMax, Order: 13}
	e := &FightEnemy{ID: 900001, Name: "probe", Shape: 32045, HP: 999999, MaxHP: 999999,
		MP: 999999, MaxMP: 999999, Order: 13, Attack: atk, Grade: 70}
	applyEnemySkills(e, []string{sid}, false, 0)
	fs := &BattleState{
		Active: true, Turn: 1, CD: map[string]int32{}, PendingCharges: map[int32]*CastPlan{},
		Sessions: map[uint32]*session{}, OpOwner: map[int32]uint32{},
		Enemies: []*FightEnemy{e},
	}
	fs.Ctx = NewTurnCtx()
	fs.Ctx.SetSource(fs)
	fs.addPlayer(p)
	fs.Participants = append(fs.Participants, p.HeroFID)
	fs.Ctx.RegisterAt(p.HeroFID, UnitHero, 1, 13)
	fs.Ctx.RegisterAt(e.ID, UnitEnemy, 2, 13)
	sess.actor = &PlayerActor{UID: 1, State: st}
	sess.battle = fs
	fs.Sessions[1] = sess
	t.Cleanup(func() {
		if sess.battle != nil {
			sess.battle.killTurnTimer()
		}
	})
	hp0 := p.HP
	casts := 0
	for _, pl := range srv.Fight().enemyTurn(sess, tables) {
		if pl.SkillID != "" && pl.SkillID != enemyAttackSkillID {
			casts++
		}
	}
	fs.Active = false
	return hp0 - p.HP, casts
}

// TestProbeEnemySkillDamage 诊断工具（本地手动跑 -run 才执行）：打印每个技能在敌方
// 侧的实际单回合伤害，用于给新单位挑技能。默认跳过，不占测试时间。
func TestProbeEnemySkillDamage(t *testing.T) {
	if testing.Short() {
		t.Skip("诊断探针")
	}
	t.Skip("诊断探针：需要时把本行注释掉再跑 go test -run TestProbeEnemySkillDamage -v")
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	tables := mustFightTables(t)
	ids := []string{"1110104", "1110204", "1420104", "1610503", "1120403", "1310104",
		"1420403", "1420404", "1330503", "1320104", "1310403", "1420803", "1610904",
		"1520504", "1430802"}
	for _, sid := range ids {
		best := int32(0)
		for i := 0; i < 2; i++ {
			if d, _ := probeEnemySkillOnce(t, srv, tables, sid, 3000); d > best {
				best = d
			}
		}
		t.Logf("skill %s atk3000 → 单回合伤害 %5d", sid, best)
	}
}
