package fs2server

// twin_revive_internal_test.go —— 同生共死「回合末原位复活」回归。
//
// 真机缺陷（uid=100008 第 21 层）：twin 复活只发了 4 加血，而客户端在执行
// 82 死亡离场时已 del_fighter 删掉实体 → 服务端血量恢复、客户端实体消失，
// 表现为「敌方退场了但战斗没结束」。

import (
	fightpkg "fs2server/internal/fight"
	"strings"
	"testing"
	"time"
)

func buildTwin21(t *testing.T) (*Server, *session, <-chan []byte, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	st := sess.actor.State
	st.Skills = []uint32{1410103, 1410203, 1410403, 1410602}
	st.Summons = nil
	st.FightSummonID = 0
	srv.DrawDoneWait = 10 * time.Second
	enemies := []*FightEnemy{
		{ID: 900001, Name: "妖狐", HP: 5000, MaxHP: 5000, MP: 100, MaxMP: 100, Order: 13, Shape: 22003},
		{ID: 900002, Name: "骷髅兵", HP: 3000, MaxHP: 3000, MP: 100, MaxMP: 100, Order: 8, Shape: 25007},
		{ID: 900003, Name: "骷髅兵", HP: 5000, MaxHP: 5000, MP: 100, MaxMP: 100, Order: 12, Shape: 25007},
		{ID: 900004, Name: "玄关弟子", HP: 5000, MaxHP: 5000, MP: 100, MaxMP: 100, Order: 14, Shape: 10002},
	}
	srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)}, enemies, FightOpts{Mode: FightModeXuanGuan, Step: 21})
	drainFrames(ch, 80*time.Millisecond)
	return srv, sess, ch, sess.battle
}

// 单杀 twin 成员：回合末必须用 40 重建实体（不是 4 加血），并站回原位。
func TestTwinReviveUses40AtBoutEnd(t *testing.T) {
	srv, sess, ch, fs := buildTwin21(t)
	m := fs.Ctx.Mech
	if m == nil || !m.has("twin") {
		t.Fatalf("第21层应装配 twin，实得 %+v", m)
	}
	t.Logf("twinIDs=%v", m.twinIDs)
	if len(m.twinIDs) < 2 {
		t.Fatal("twin 未绑定两只")
	}
	target := m.twinIDs[0]
	origOrder := fs.enemyByID(target).Order
	fs.enemyByID(target).MP = 1 // 死亡前耗蓝，复活必须同步回满（H-5）

	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	drainFrames(ch, 20*time.Millisecond)
	// 只杀 target（另一只仍活着 → 满足 deadN==1）
	kill := &CastPlan{CasterID: int32(sess.actor.State.UID), SkillID: "1410103",
		Groups: []ActionGroup{{Rows: []EffectRow{{Target: target, Value: -99999, Kind: "hp", Hit: true}}}}}
	srv.Fight().castPlan(sess, kill, tables)

	if hp := fs.enemyByID(target).HP; hp > 0 {
		t.Fatalf("复活应当延后到回合末，此刻不该恢复：HP=%d", hp)
	}
	if len(m.twinPending) == 0 {
		t.Fatal("未登记待复活")
	}

	// 回合末冲刷
	sent := drainFrames(ch, 20*time.Millisecond)
	srv.XuanGuan().flushTwinRevives(sess, tables)
	frames := drainFrames(ch, 120*time.Millisecond)
	all := ""
	for _, f := range sent {
		all += fightMsgPayload(f) + "\n"
	}
	for _, f := range frames {
		all += fightMsgPayload(f) + "\n"
	}
	if !strings.Contains(all, "40,") {
		t.Fatalf("复活必须用 40 重建实体（客户端 82 已 del_fighter）：\n%s", all)
	}
	want := "40," + itoa32(target)
	if !strings.Contains(all, want) {
		t.Fatalf("40 帧未包含被复活单位 %d：\n%s", target, all)
	}
	// 15 必须在 40 之后（40 重建 prop_mgr 会清零血量）
	i40 := strings.Index(all, want)
	i15 := strings.Index(all, "15,"+itoa32(target)+",iHpMax")
	if i15 < 0 {
		t.Fatalf("复活后缺 15 血条帧：\n%s", all)
	}
	if i15 < i40 {
		t.Fatalf("15 必须晚于 40（否则血条帧先到被丢弃）：\n%s", all)
	}
	// 原位：40 行里的 order 应为原 order
	line := all[i40:]
	if !strings.Contains(line[:minInt(len(line), 60)], ",2,"+itoa32(origOrder)+",") {
		t.Fatalf("未按原位复活（期望 force=2 order=%d）：\n%s", origOrder, line[:minInt(len(line), 80)])
	}
	if fs.enemyByID(target).HP != fs.enemyByID(target).MaxHP {
		t.Fatalf("复活后应满血：%d/%d", fs.enemyByID(target).HP, fs.enemyByID(target).MaxHP)
	}
	if e := fs.enemyByID(target); e.MP != e.MaxMP {
		t.Fatalf("复活后 MP 必须与下发的满蓝一致：%d/%d", e.MP, e.MaxMP)
	}
	if len(m.twinPending) != 0 {
		t.Fatal("待复活队列未清空（会重复复活）")
	}
}

// 双杀：twin 两只同组致死 → 都不复活（永久死亡），且允许收场。
func TestTwinDoubleKillNoRevive(t *testing.T) {
	srv, sess, ch, fs := buildTwin21(t)
	m := fs.Ctx.Mech
	a, b := m.twinIDs[0], m.twinIDs[1]
	tables, _ := fightpkg.LoadFightTables()
	plan := &CastPlan{CasterID: int32(sess.actor.State.UID), SkillID: "1410203",
		Groups: []ActionGroup{{
			Rows: []EffectRow{
				{Target: a, Value: -99999, Kind: "hp", Hit: true},
				{Target: b, Value: -99999, Kind: "hp", Hit: true},
			},
			Dies: []int32{a, b},
		}}}
	srv.Fight().castPlan(sess, plan, tables)
	if len(m.twinPending) != 0 {
		t.Fatalf("双杀不该登记复活：%v", m.twinPending)
	}
	if fs.enemyByID(a).HP > 0 || fs.enemyByID(b).HP > 0 {
		t.Fatal("双杀应永久死亡")
	}
	drainFrames(ch, 50*time.Millisecond)
}

// 待复活期间不允许收场（否则复活被跳过）。
func TestTwinPendingBlocksFinish(t *testing.T) {
	_, _, _, fs := buildTwin21(t)
	m := fs.Ctx.Mech
	m.twinPending[m.twinIDs[0]] = 3000
	if m.canFinish(fs) {
		t.Fatal("有待复活单位时不该允许收场")
	}
	m.twinPending = map[int32]int32{}
	if !m.canFinish(fs) {
		t.Fatal("无待复活时应允许收场")
	}
}

func itoa32(v int32) string {
	if v == 0 {
		return "0"
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	return string(buf[i:])
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// 帧序约束（真机「待机回合看不到实体」修复）：
//
//	62 正式登记 → 40 动作组建实体 → 15 血条，且全部早于 20 回合结束。
func TestTwinReviveFrameOrder(t *testing.T) {
	srv, sess, ch, fs := buildTwin21(t)
	m := fs.Ctx.Mech
	target := m.twinIDs[0]
	tables, err := fightpkg.LoadFightTables()
	if err != nil {
		t.Fatalf("fightpkg.LoadFightTables: %v", err)
	}
	drainFrames(ch, 20*time.Millisecond)

	kill := &CastPlan{CasterID: int32(sess.actor.State.UID), SkillID: "1410103",
		Groups: []ActionGroup{{Rows: []EffectRow{{Target: target, Value: -99999, Kind: "hp", Hit: true}}}}}
	srv.Fight().castPlan(sess, kill, tables)

	// 走完整结算（内部会 flushTwinRevives 再发 20）
	fs.beginTurn()
	srv.Fight().settleTurn(fs, sess, []int32{int32(sess.actor.State.UID)}, nil)
	frames := drainFrames(ch, 200*time.Millisecond)

	all := ""
	for _, f := range frames {
		all += fightMsgPayload(f) + "\n"
	}
	ti := itoa32(target)
	i62 := strings.Index(all, "62,"+ti+",")
	i40 := strings.Index(all, "40,"+ti+",")
	i15 := strings.Index(all, "15,"+ti+",iHpMax")
	i20 := strings.Index(all, "20 回合结束")
	// 解码器把 20 打印成中文名，用原始 id 再找一次
	if i20 < 0 {
		i20 = strings.Index(all, "\n20\n")
	}
	if i62 < 0 || i40 < 0 || i15 < 0 {
		t.Fatalf("缺复活帧：62=%d 40=%d 15=%d\n%s", i62, i40, i15, all)
	}
	if !(i62 < i40 && i40 < i15) {
		t.Fatalf("帧序应为 62→40→15，实得 %d/%d/%d\n%s", i62, i40, i15, all)
	}
	if i20 >= 0 && i15 > i20 {
		t.Fatalf("复活必须早于 20 回合结束（否则被归入下一回合，待机时看不到实体）\n%s", all)
	}
	t.Logf("帧序 OK: 62@%d 40@%d 15@%d 20@%d", i62, i40, i15, i20)
}
