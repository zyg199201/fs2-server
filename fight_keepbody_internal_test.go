package fs2server

import (
	"fmt"
	"strconv"
	"testing"

	"fs2server/internal/fightbuilder"
)

// fight_keepbody_internal_test.go —— 死亡留尸（2026-12-14 真机「角色死亡即退场，
// 尸体没了，复活技找不到施法目标」）。
//
// 病灶在 WireBuilder.Build：凡是进 Dies 的目标都无条件发 `50,die` + `82`。
// 客户端 do_skill.lua.dec 的倒地分支 on_finish 是 `die and not quit`——同组一旦
// 带 82（quit_list），倒地动画结束就不 add_die_addon 立碑，还额外跑
// action_quit_fight 把该 fighter 摘出战场。于是玩家一死就从画面和战场单位表里
// 消失，revive 选目标时 self:get_fighter(target_id) 返回 nil。
//
// 修法：我方单位（ownerOfFID 只登记己方英雄/灵兽/法宝）死亡只发 50,die；
// 敌方照旧发 82 离场。阵营判定放在 markDies（它拿得到 BattleState）。

func cmdHasFID(cmds []fightbuilder.Cmd, id int32, fid int32) bool {
	idStr := strconv.Itoa(int(id))
	fidStr := strconv.Itoa(int(fid))
	for _, c := range cmds {
		row := []interface{}(c)
		if len(row) < 2 {
			continue
		}
		if fmt.Sprint(row[0]) != idStr {
			continue
		}
		if fmt.Sprint(row[1]) == fidStr {
			return true
		}
	}
	return false
}

// TestPlayerDeathKeepsBodyNoQuit 我方英雄致死：有 50,die，无 82；敌方同时致死：仍有 82。
func TestPlayerDeathKeepsBodyNoQuit(t *testing.T) {
	_, sess, _, fs := auditFixture2(t)
	heroFID := int32(sess.actor.State.UID)
	tables := mustFightTables(t)

	const enemyFID int32 = 900001
	plan := &CastPlan{
		CasterID: enemyFID,
		SkillID:  "1110101",
		Force:    2,
		Order:    1,
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: heroFID, Value: -99999, Kind: "hp", Hit: true},
				{Target: enemyFID, Value: -99999, Kind: "hp", Hit: true},
			},
		}},
	}
	markDies(fs, plan)

	if !plan.KeepBody[heroFID] {
		t.Fatalf("我方英雄 %d 致死应登记 KeepBody（留尸），实得 %v", heroFID, plan.KeepBody)
	}
	if plan.KeepBody[enemyFID] {
		t.Fatalf("敌方 %d 致死不该登记 KeepBody（照旧离场）", enemyFID)
	}

	cmds, err := ComposeCast(plan, tables)
	if err != nil {
		t.Fatalf("ComposeCast: %v", err)
	}
	if !cmdHasFID(cmds, 50, heroFID) {
		t.Fatalf("我方英雄致死缺 50,die，帧: %v", cmds)
	}
	if cmdHasFID(cmds, 82, heroFID) {
		t.Fatalf("我方英雄致死不该发 82 死亡离场（客户端会摘掉实体），帧: %v", cmds)
	}
	if !cmdHasFID(cmds, 50, enemyFID) {
		t.Fatalf("敌方致死缺 50,die，帧: %v", cmds)
	}
	if !cmdHasFID(cmds, 82, enemyFID) {
		t.Fatalf("敌方致死应保留 82 死亡离场，帧: %v", cmds)
	}
}

// TestSummonKeepBodyOnlyWhenSelfRevivable 灵兽留尸口径：只有「自身能复活」
// （495 重生 / on_death 的 revive，如玄火针 163050）才留尸；其余一律 82 离场。
func TestSummonKeepBodyOnlyWhenSelfRevivable(t *testing.T) {
	_, sess, _, _, _, _ := newSummonHookSession(t)
	fs := sess.battle
	if !keepBodyOnDeath(fs, 77701) {
		t.Fatal("带 495 重生的灵兽应留尸（尸体可被自身复活拉回）")
	}
	// 去掉 495，只留 375 同仇敌忾（替补上场，不复活自身）。
	fs.Ctx.SetPassives(77701, []string{"375"})
	if keepBodyOnDeath(fs, 77701) {
		t.Fatal("无重生 / 无 on_death revive 的灵兽不该留尸，应一律 82 离场")
	}
	if keepBodyOnDeath(fs, 200003101) {
		t.Fatal("法宝不属可复活单位，不该留尸")
	}
}

// TestSummonDeathSendsQuitWithoutReviveTrait 端到端：无复活特性的灵兽致死，
// 帧里 50,die + 82 都在（倒地即离场），与我方英雄只发 50,die 形成对照。
func TestSummonDeathSendsQuitWithoutReviveTrait(t *testing.T) {
	_, sess, _, tables, fight, _ := newSummonHookSession(t)
	fs := sess.battle
	fs.Ctx.SetPassives(77701, []string{"375"})
	fight.HP = 2000

	plan := &CastPlan{
		CasterID: 900001,
		SkillID:  "1110101",
		Force:    2,
		Order:    1,
		Groups: []ActionGroup{{
			Rows: []EffectRow{{Target: 77701, Value: -9999, Kind: "hp", Hit: true}},
		}},
	}
	markDies(fs, plan)
	if plan.KeepBody[77701] {
		t.Fatalf("无复活特性的灵兽不该登记 KeepBody")
	}
	cmds, err := ComposeCast(plan, tables)
	if err != nil {
		t.Fatalf("ComposeCast: %v", err)
	}
	if !cmdHasFID(cmds, 50, 77701) {
		t.Fatalf("灵兽致死缺 50,die，帧: %v", cmds)
	}
	if !cmdHasFID(cmds, 82, 77701) {
		t.Fatalf("无复活特性的灵兽应发 82 离场，帧: %v", cmds)
	}
}

// TestSummonKeepBodyStaysSelectableForRevive 留尸后尸体仍在战斗单位表里，复活目标解析
// （include_dead，只取 hp<=0）仍能选到它。
func TestKeepBodyStaysSelectableForRevive(t *testing.T) {
	_, sess, _, fs := auditFixture2(t)
	heroFID := int32(sess.actor.State.UID)

	// 落库到 0：尸体留在 Players 里（未从战场摘除）。
	if p := fs.playerOfFID(heroFID); p != nil {
		p.HP = 0
	} else {
		t.Fatalf("找不到英雄 %d 的 FightPlayer", heroFID)
	}

	if hp, _, ok := fs.HPInfo(heroFID); !ok || hp != 0 {
		t.Fatalf("尸体血量应可查且为 0，实得 hp=%d ok=%v", hp, ok)
	}
	if fs.playerOfFID(heroFID) == nil {
		t.Fatalf("尸体不该从 Players 摘除")
	}
}
