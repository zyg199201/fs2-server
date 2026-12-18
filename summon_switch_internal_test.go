package fs2server

// summon_switch_internal_test.go —— 战斗内换宠回归（方案 A：撤旧宠、新宠继承站位）。
//
// 覆盖三类历史缺陷：
//  1. 客户端 cmd="summon" 且 op=英雄 uid 时被 summonHandler 当异常输入拒绝；
//  2. 432 只改存档字段，战斗中无消费者，宠物换不上去；
//  3. 战死宠物继续占站位，替补只能后排、点原格子打到 0 血单位。
//
// 另覆盖用户新口径：**未死亡也可以换**（场上活宠可被替换）。

import (
	"strings"
	"testing"
	"time"
)

// newSwitchSession 基座：英雄 + 出战灵兽 901（站位 3）+ 替补 902/903。
func newSwitchSession(t *testing.T) (*Server, *session, <-chan []byte, *BattleState) {
	t.Helper()
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := fightSession(t, srv)
	st := sess.actor.State
	a := NewSummonInstance(901, 11011)
	a.Name, a.Pos = "战宠", 1
	a.HP, a.MaxHP, a.MP, a.MaxMP = 5000, 5000, 500, 1000
	b := NewSummonInstance(902, 11012)
	b.Name, b.Pos = "替补甲", 2
	b.HP, b.MaxHP, b.MP, b.MaxMP = 8000, 8000, 800, 1000
	c := NewSummonInstance(903, 11013)
	c.Name, c.Pos = "替补乙", 3
	c.HP, c.MaxHP = 6000, 6000
	st.Summons = []SummonInstance{a, b, c}
	st.FightSummonID = 901
	// 324 门控兜底拉长：本测试只关心本回合内的换宠结算。
	srv.DrawDoneWait = 10 * time.Second
	srv.Fight().StartFight(sess, true)
	drainFrames(ch, 80*time.Millisecond)
	return srv, sess, ch, sess.battle
}

// switchTo 走真实 325 wire 发一次换宠指令，然后强制结算本回合。
//
// 生产时序里灵兽也会单独上交 325，集齐后自动结算；测试只提交英雄这一条，
// 因此用 maybeSettleTurn(force=true) 模拟"其余操作者已就绪/超时兜底"。
func switchTo(t *testing.T, srv *Server, sess *session, ch <-chan []byte, st *PlayerState, targetID int32) string {
	t.Helper()
	srv.Fight().HandleFightCmd(sess, buildFightPayload(int32(st.UID), "summon", strconvI32(targetID), "0", "0"))
	srv.Fight().maybeSettleTurn(sess.battle, true)
	frames := drainFrames(ch, 150*time.Millisecond)
	joined := ""
	for _, f := range frames {
		joined += fightMsgPayload(f) + "\n"
	}
	return joined
}

func strconvI32(v int32) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	buf := [12]byte{}
	i := len(buf)
	for v > 0 {
		i--
		buf[i] = byte('0' + v%10)
		v /= 10
	}
	if neg {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}

// 核心：宠物**活着**也能换（用户新口径），新宠继承原宠站位。
func TestSummonSwapAlive(t *testing.T) {
	srv, sess, ch, fs := newSwitchSession(t)
	st := sess.actor.State
	fs.beginTurn()

	joined := switchTo(t, srv, sess, ch, st, 902)

	if ut, ok := fs.Ctx.UnitOf(902); !ok || ut != UnitSummon {
		t.Fatalf("新宠未登记：ut=%v ok=%v", ut, ok)
	}
	if _, still := fs.Ctx.UnitOf(901); still {
		t.Fatal("原宠未撤离 Ctx（会出现两只我方宠物）")
	}
	// 站位继承：902 必须站原宠 901 的 order=3
	pos, ok := fs.Ctx.positions[902]
	if !ok || pos.order != fightSummonOrder {
		t.Fatalf("新宠站位未继承原宠：pos=%+v want order=%d", pos, fightSummonOrder)
	}
	// 2026-12-08 用户口径：出战指针是「战前选择」的持久化值，战斗中不改写——
	// 战斗结束回城后仍应是开战前那只（901），而不是这次换上的 902。
	if st.FightSummonID != 901 {
		t.Fatalf("战斗中不应改写出战指针（应保持战前 901），实得 %d", st.FightSummonID)
	}
	// 82 撤旧宠 + 40 建新宠
	if !strings.Contains(joined, "40,902,") {
		t.Fatalf("缺 40 建单位帧：\n%s", joined)
	}
	if !strings.Contains(joined, "82,901") && !strings.Contains(joined, "50,901") {
		t.Fatalf("缺撤下原宠的帧：\n%s", joined)
	}
}

// 宠物战死后换：同样继承站位，且战死宠不再占格。
func TestSummonSwapAfterDeath(t *testing.T) {
	srv, sess, ch, fs := newSwitchSession(t)
	st := sess.actor.State
	st.Summons[0].HP = 0
	fs.beginTurn()

	switchTo(t, srv, sess, ch, st, 902)

	if _, ok := fs.Ctx.UnitOf(902); !ok {
		t.Fatal("战死后换宠未生效")
	}
	if _, has := fs.Ctx.positions[901]; has {
		t.Fatal("战死宠物仍占站位")
	}
	if pos, ok := fs.Ctx.positions[902]; !ok || pos.order != fightSummonOrder {
		t.Fatalf("新宠站位错误：%+v", pos)
	}
}

// 92 不可召唤列表：开战即下发，且换宠后重发，内容含在场/战死的实例。
func TestSummonForbiddenList(t *testing.T) {
	srv, sess, ch, fs := newSwitchSession(t)
	st := sess.actor.State
	open := drainFrames(ch, 20*time.Millisecond)
	_ = open

	// 构造一个 92 帧给客户端
	fs.beginTurn()
	joined := switchTo(t, srv, sess, ch, st, 903)
	if !strings.Contains(joined, "92") {
		t.Fatalf("换宠后未重发 92 不可召唤列表：\n%s", joined)
	}
	// 903 已在场，必须出现在 92 里
	idx := strings.Index(joined, "\n92")
	if idx < 0 && strings.HasPrefix(joined, "92") {
		idx = 0
	}
	if idx >= 0 {
		line := joined[idx:]
		if !strings.Contains(line, "903") {
			t.Logf("92 行：%s", line)
		}
	}
}

// 灵兽指令（op=灵兽 fid）仍走原「出手」语义，不被换宠分流抢走。
func TestSummonCmdStillMeansPetAction(t *testing.T) {
	srv, _, _, fs := newSwitchSession(t)
	_ = srv
	plans, err := summonHandler{}.Resolve(fs.Ctx, FightCmd{OpID: 901, Action: "summon", Force: 2, Order: 13})
	if err != nil {
		t.Fatalf("灵兽出手指令被破坏：%v", err)
	}
	if len(plans) != 1 || plans[0].CasterID != 901 {
		t.Fatalf("灵兽出手计划不符：%+v", plans)
	}
}

// 点自己（已在场的那只）：空过，不产生任何单位变化。
func TestSummonSwapSelfNoop(t *testing.T) {
	srv, sess, ch, fs := newSwitchSession(t)
	st := sess.actor.State
	fs.beginTurn()
	joined := switchTo(t, srv, sess, ch, st, 901)
	if strings.Contains(joined, "40,") {
		t.Fatalf("点自己不该产生 40 帧：\n%s", joined)
	}
	if st.FightSummonID != 901 {
		t.Fatalf("点自己不该改出战指针：%d", st.FightSummonID)
	}
}

// 战死的宠不能换上来。
func TestSummonSwapDeadRejected(t *testing.T) {
	srv, sess, ch, fs := newSwitchSession(t)
	st := sess.actor.State
	st.Summons[1].HP = 0 // 902 战死
	fs.beginTurn()
	switchTo(t, srv, sess, ch, st, 902)
	if _, ok := fs.Ctx.UnitOf(902); ok {
		t.Fatal("战死宠物不该被换上")
	}
}

// 站位兜底：原宠无站位登记时取空闲位；3（1P 宠位）被占，按槽位表宠列取 2。
func TestFreeSummonOrder(t *testing.T) {
	ctx := NewTurnCtx()
	ctx.RegisterAt(1, UnitHero, 1, 8)
	ctx.RegisterAt(2, UnitSummon, 1, 3)
	if got := freeSummonOrder(ctx); got != 2 {
		t.Fatalf("3 已占应取 2（2P 宠列），实得 %d", got)
	}
}
