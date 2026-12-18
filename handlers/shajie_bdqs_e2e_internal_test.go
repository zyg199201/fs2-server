package handlers

import (
	"testing"

	"fs2server"
)

// shajie_bdqs_e2e_internal_test.go —— 冰冻岐山三关端到端回归（2026-12-14）。
//
// 【定位】设计文档 §7/§8 的机制与编成，落到 shajie_flow_data.json 之后是否真能
// 被阶段引擎读出来、真能按顺序走完。引擎侧单元测试（火堆解封 / 蛛卵孵化 /
// 可选实体计数 / 三条战斗成就）已各自覆盖内部逻辑，这里只钉三件事：
//   1) 数据能被引擎正确装配（编成、可选实体、作用点、传送阵）；
//   2) 9 节点链按 strict_order 真能推进到底并结算；
//   3) 冰原计数只统计「真做过的」——没带符的玩家点不动，也不会虚增。
//
// 【口径来源】数值全部读数据文件，测试里不重复硬编码期望值以外的口径；
// 期望值取设计稿普通难度一列（§8 编成总表）。

// bdqsFixture 进入冰冻岐山（普通难度）并接好阶段引擎钩子。
func bdqsFixture(t *testing.T) *flowFixture {
	t.Helper()
	f := newFlowFixture(t)
	f.flow.ShortcutItem = func(uid uint32, types []string) {}
	// 真发道具：任务道具在真机走 GrantItem（写 BagStacks 后 SyncItemTotals），
	// 只打桩记录会让「持有火符/水符才能交互」永远判 false，测不出真实门槛。
	f.flow.GrantItem = func(a *fs2server.PlayerActor, cType string, amount uint32) {
		if err := GrantItem(a, f.cfg, cType, amount); err != nil {
			t.Logf("发放 %s x%d 失败: %v", cType, amount, err)
		}
	}
	for _, uid := range []uint32{1, 2, 3} {
		a := f.w.ByUID(uid)
		if a == nil || a.State == nil {
			t.Fatalf("缺 uid=%d 的世界角色", uid)
		}
		// 冰岐主表要求 111 级五阶境界。
		a.State.Level = 111
		a.State.JIngjie = 5
	}
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "冰冻岐山")
	f.vm.SetCopyID(f.teamID, 108)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("冰冻岐山进本失败")
	}
	f.flow.OnStageSceneEntered(1, f.flow.stageSceneOf("冰冻岐山"))
	return f
}

// bdqsIDs 按 data 里 entities 的顺序返回某节点的动态实体 id。
func bdqsIDs(t *testing.T, f *flowFixture, quest string) []int32 {
	t.Helper()
	node, _, ok := f.flowData.Node("冰冻岐山", quest)
	if !ok {
		t.Fatalf("阶段配置缺任务 %s", quest)
	}
	scene := f.flow.stageSceneOf("冰冻岐山")
	ids := make([]int32, 0, len(node.Entities))
	for i := range node.Entities {
		ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
	}
	return ids
}

// bdqsNode 取节点配置（断言数据本身，不猜）。
func bdqsNode(t *testing.T, f *flowFixture, quest string) fs2server.ShajieFlowNode {
	t.Helper()
	node, _, ok := f.flowData.Node("冰冻岐山", quest)
	if !ok {
		t.Fatalf("阶段配置缺任务 %s", quest)
	}
	return node
}

// bdqsEnemy 按名字取本场编成里的单位（同名多只取第一只）。
func bdqsEnemy(t *testing.T, f *flowFixture, name string) *fs2server.FightEnemy {
	t.Helper()
	for _, e := range f.enemies {
		if e != nil && e.Name == name {
			return e
		}
	}
	t.Fatalf("本场编成里没有 %s: %v", name, bdqsNames(f.enemies))
	return nil
}

// bdqsCount 统计本场编成里某名字的单位数。
func bdqsCount(f *flowFixture, name string) int {
	n := 0
	for _, e := range f.enemies {
		if e != nil && e.Name == name {
			n++
		}
	}
	return n
}

// bdqsHasSkill 判断单位技能组里是否有某 id（skills_data by_id 口径）。
func bdqsHasSkill(e *fs2server.FightEnemy, id string) bool {
	if e == nil {
		return false
	}
	for _, s := range e.Skills {
		if s.ID == id {
			return true
		}
	}
	return false
}

func bdqsNames(es []*fs2server.FightEnemy) []string {
	out := make([]string, 0, len(es))
	for _, e := range es {
		if e != nil {
			out = append(out, e.Name)
		}
	}
	return out
}

// TestBdqs_Stage1BonfireAndTwin：进本 → 姜子牙发双符 → 费仲尤浑编成（泼水兵会冰封、
// 火堆可打可解封、双子互相喊话）。
func TestBdqs_Stage1BonfireAndTwin(t *testing.T) {
	f := bdqsFixture(t)

	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0000" {
		t.Fatalf("进本应停在姜子牙节点: %+v ok=%v", q, ok)
	}
	// 姜子牙：对话即完成，节点奖励发火符 + 水符。
	for _, id := range bdqsIDs(t, f, "sj_bdqsM0000") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话姜子牙（实体 %d）应被处理", id)
		}
	}
	st := f.w.ByUID(1).State
	if !bagHasCType(st, "RW01140") {
		t.Fatalf("姜子牙应发火符 RW01140: bag=%v items=%v", st.BagStacks, st.Items)
	}
	if !bagHasCType(st, "RW01141") {
		t.Fatalf("姜子牙应发水符 RW01141: bag=%v items=%v", st.BagStacks, st.Items)
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0002" {
		t.Fatalf("姜子牙后应到少年士兵: %+v ok=%v", q, ok)
	}

	// 少年士兵：交代冰原情况。
	for _, id := range bdqsIDs(t, f, "sj_bdqsM0002") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话少年士兵（实体 %d）应被处理", id)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM001" {
		t.Fatalf("少年士兵后应到费仲尤浑: %+v ok=%v", q, ok)
	}

	// 第一关开战：BOSS 双子 + 泼水兵 2 + 火堆 1。
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("点击费仲尤浑应开战")
	}
	if got := len(f.enemies); got != 5 {
		t.Fatalf("第一关单位数=%d want 5: %v", got, bdqsNames(f.enemies))
	}
	fei := bdqsEnemy(t, f, "费仲")
	if !fei.IsBoss || fei.HP != 10563 {
		t.Fatalf("费仲 boss=%v HP=%d want true/10563（普通）", fei.IsBoss, fei.HP)
	}
	you := bdqsEnemy(t, f, "尤浑")
	if you.HP != 9645 {
		t.Fatalf("尤浑 HP=%d want 9645（普通）", you.HP)
	}
	// 泼水兵（官方稿「哈罗」，判定为蛤蟆形泼水兵）：会冰封术，是本关唯一的控制来源。
	if n := bdqsCount(f, "泼水兵"); n != 2 {
		t.Fatalf("泼水兵数=%d want 2", n)
	}
	bing := bdqsEnemy(t, f, "泼水兵")
	if bing.Shape != 32010 || bing.HP != 1378 {
		t.Fatalf("泼水兵=%d/HP%d want 32010/1378", bing.Shape, bing.HP)
	}
	if !bdqsHasSkill(bing, "1420101") {
		t.Fatalf("泼水兵应会冰封术 1420101: %+v", bing.Skills)
	}
	// 火堆：物件型、不参与击杀、被命中解封全队并回 6%。
	fire := bdqsEnemy(t, f, "火堆")
	if !fire.Object || !fire.PurgeOnHit {
		t.Fatalf("火堆 object=%v purge=%v want true/true", fire.Object, fire.PurgeOnHit)
	}
	if !fire.SupportOnly || !fire.Surrender {
		t.Fatalf("火堆应 support_only+surrender（不参战、友军清空即退场）: %+v", fire)
	}
	if fire.PurgeHealRatio < 0.059 || fire.PurgeHealRatio > 0.061 {
		t.Fatalf("火堆解封回血比例=%v want 0.06", fire.PurgeHealRatio)
	}
	if fire.PurgeBubble == "" {
		t.Fatal("火堆应有解封喊话（客户端要靠它解释「冰化了」）")
	}

	// 三人结算 → 推进到火符解印节点。
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0011" {
		t.Fatalf("赢下第一关应到解封符印: %+v ok=%v", q, ok)
	}
}

// TestBdqs_IcefieldCounters：水符冻商兵、火符救百姓都是「可选实体」，
// 只记账不卡节点；没带符的玩家点不动，计数不虚增。
func TestBdqs_IcefieldCounters(t *testing.T) {
	f := bdqsFixture(t)

	node := bdqsNode(t, f, "sj_bdqsM0012")
	if len(node.Entities) != 9 {
		t.Fatalf("冰原商兵节点实体数=%d want 9（8 商兵 + 蛛网洞口）", len(node.Entities))
	}
	for i, e := range node.Entities {
		if i < 8 {
			if !e.Optional || e.Tool != "RW01141" || e.CountKey != "bdqs_soldier_frozen" {
				t.Fatalf("商兵 %s optional=%v tool=%q key=%q want true/RW01141/bdqs_soldier_frozen",
					e.Key, e.Optional, e.Tool, e.CountKey)
			}
			continue
		}
		if e.Optional {
			t.Fatalf("承完成判定的蛛网洞口不能是可选实体: %s", e.Key)
		}
	}

	f.flow.advanceQuestTo(1, "冰冻岐山", "sj_bdqsM0012")
	ids := bdqsIDs(t, f, "sj_bdqsM0012")
	st := f.w.ByUID(1).State

	// 没带水符：点不动，也不记账。
	if f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityKill) {
		t.Fatal("未持水符点商兵应被拒绝")
	}
	if st.ShajieCounters["bdqs_soldier_frozen"] != 0 {
		t.Fatalf("被拒绝的交互不应记账: %+v", st.ShajieCounters)
	}

	// 发水符（实例映射走 ItemInst 兜底，不依赖背包档位）。
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	st.Items["RW01141"] = 1
	st.ItemInst["RW01141"] = 9001
	// 救百姓要火符：本用例只关心冰原计数，火符直接持有一张。
	st.Items["RW01140"] = 1
	st.ItemInst["RW01140"] = 9002

	for i := 0; i < 8; i++ {
		if !f.flow.OnStageEntityAction(1, ids[i], fs2server.ShajieEntityKill) {
			t.Fatalf("持水符冻第 %d 只商兵应被处理", i+1)
		}
	}
	if got := st.ShajieCounters["bdqs_soldier_frozen"]; got != 8 {
		t.Fatalf("冻住商兵计数=%d want 8", got)
	}
	// 可选实体不推进节点：8 只全冻完仍停在冰原节点。
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0012" {
		t.Fatalf("只冻商兵不应完成节点: %+v ok=%v", q, ok)
	}

	// 蛛网洞口（承完成判定）＋ 8 只商兵全清 → 推进。
	if !f.flow.OnStageEntityAction(1, ids[8], fs2server.ShajieEntityTalk) {
		t.Fatal("对话蛛网洞口应被处理")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0013" {
		t.Fatalf("冰原清完应到救百姓: %+v ok=%v", q, ok)
	}

	// 救百姓：火符门槛同口径。
	saveNode := bdqsNode(t, f, "sj_bdqsM0013")
	saveIDs := bdqsIDs(t, f, "sj_bdqsM0013")
	if len(saveIDs) != 5 {
		t.Fatalf("救百姓节点实体数=%d want 5（4 百姓 + 少年士兵）", len(saveIDs))
	}
	for i := 0; i < 4; i++ {
		e := saveNode.Entities[i]
		if !e.Optional || e.Tool != "RW01140" || e.CountKey != "bdqs_civil_saved" {
			t.Fatalf("百姓 %s optional=%v tool=%q key=%q want true/RW01140/bdqs_civil_saved",
				e.Key, e.Optional, e.Tool, e.CountKey)
		}
		if !f.flow.OnStageEntityAction(1, saveIDs[i], fs2server.ShajieEntityTalk) {
			t.Fatalf("救第 %d 个百姓应被处理", i+1)
		}
	}
	if got := st.ShajieCounters["bdqs_civil_saved"]; got != 4 {
		t.Fatalf("救出百姓计数=%d want 4", got)
	}
	// 队伍局：队友也各记一份（成就按人发）。
	if got := f.w.ByUID(2).State.ShajieCounters["bdqs_civil_saved"]; got != 4 {
		t.Fatalf("队友百姓计数=%d want 4（按人各记一份）", got)
	}

	if !f.flow.OnStageEntityAction(1, saveIDs[4], fs2server.ShajieEntityTalk) {
		t.Fatal("对话少年士兵应被处理")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM002" {
		t.Fatalf("救完百姓应到蜘蛛精: %+v ok=%v", q, ok)
	}
}

// TestBdqs_Stage2Eggs：蜘蛛精编成 —— 6 颗蛛卵每 3 回合孵 2 只小蜘蛛，
// 场上小蜘蛛上限 12。
func TestBdqs_Stage2Eggs(t *testing.T) {
	f := bdqsFixture(t)
	f.flow.advanceQuestTo(1, "冰冻岐山", "sj_bdqsM002")

	if !f.flow.StartBossFight(1, "蜘蛛精") {
		t.Fatal("点击蜘蛛精应开战")
	}
	if got := len(f.enemies); got != 7 {
		t.Fatalf("第二关单位数=%d want 7（蜘蛛精 + 6 蛛卵）: %v", got, bdqsNames(f.enemies))
	}
	boss := bdqsEnemy(t, f, "蜘蛛精")
	if boss.HP != 17224 || boss.Shape != 32012 {
		t.Fatalf("蜘蛛精=%d/HP%d want 32012/17224", boss.Shape, boss.HP)
	}
	if n := bdqsCount(f, "蛛卵"); n != 6 {
		t.Fatalf("蛛卵数=%d want 6", n)
	}
	egg := bdqsEnemy(t, f, "蛛卵")
	if egg.HatchTurns != 3 || egg.HatchLimit != 12 {
		t.Fatalf("蛛卵 hatch_turns=%d limit=%d want 3/12", egg.HatchTurns, egg.HatchLimit)
	}
	if len(egg.HatchUnits) != 2 {
		t.Fatalf("每颗卵孵化数=%d want 2", len(egg.HatchUnits))
	}
	for i, u := range egg.HatchUnits {
		if u.Name != "小蜘蛛" || u.HP != 738 || u.Shape != 24008 {
			t.Fatalf("第 %d 只孵化物=%+v want 小蜘蛛/24008/HP738", i+1, u)
		}
		if u.Order < 7 || u.Order > 36 {
			t.Fatalf("孵化物 order=%d 越界（有效段 7-36）", u.Order)
		}
	}
}

// TestBdqs_Stage3RageAndBreak：鲁雄带两只尸巫当阵眼、四只尸兵无限复活；
// 尸巫活着就一直给鲁雄回血，杀人涨怒气、怒气满转狂暴。
func TestBdqs_Stage3RageAndBreak(t *testing.T) {
	f := bdqsFixture(t)
	f.flow.advanceQuestTo(1, "冰冻岐山", "sj_bdqsM003")

	if !f.flow.StartBossFight(1, "鲁雄") {
		t.Fatal("点击鲁雄应开战")
	}
	if got := len(f.enemies); got != 8 {
		t.Fatalf("第三关单位数=%d want 8（鲁雄 + 2 尸巫 + 4 尸兵 + 火堆）: %v", got, bdqsNames(f.enemies))
	}
	boss := bdqsEnemy(t, f, "鲁雄")
	if boss.HP != 18916 || boss.Shape != 32083 {
		t.Fatalf("鲁雄=%d/HP%d want 32083/18916", boss.Shape, boss.HP)
	}
	if boss.Soul == nil || boss.Soul.Max != 3 || boss.Soul.PerKill != 1 {
		t.Fatalf("鲁雄怒气配置=%+v want max3/per_kill1", boss.Soul)
	}

	// 阵眼：两只尸巫，只挂增益不出手，死了给鲁雄 2 层怒气。
	if n := bdqsCount(f, "尸巫"); n != 2 {
		t.Fatalf("尸巫数=%d want 2（阵眼）", n)
	}
	witch := bdqsEnemy(t, f, "尸巫")
	if !witch.SupportOnly || witch.SoulOnDeath != 2 {
		t.Fatalf("尸巫 support_only=%v soul_on_death=%d want true/2", witch.SupportOnly, witch.SoulOnDeath)
	}
	if witch.AuraStat != "heal" || witch.AuraValue != 568 {
		t.Fatalf("尸巫光环 stat=%q value=%v want heal/568（普通）", witch.AuraStat, witch.AuraValue)
	}

	// 尸兵：2 回合复活、无限次，死了给 1 层怒气。
	if n := bdqsCount(f, "尸兵"); n != 4 {
		t.Fatalf("尸兵数=%d want 4", n)
	}
	soldier := bdqsEnemy(t, f, "尸兵")
	if soldier.ReviveTurns != 2 || soldier.SoulOnDeath != 1 {
		t.Fatalf("尸兵 revive_turns=%d soul_on_death=%d want 2/1",
			soldier.ReviveTurns, soldier.SoulOnDeath)
	}
	if soldier.ReviveLeft != -1 {
		t.Fatalf("尸兵复活次数=%d want -1（无限复活，破阵才是关键）", soldier.ReviveLeft)
	}

	// 火堆同样是物件型：本关额外给「被打就解封」这一条保命线。
	fire := bdqsEnemy(t, f, "火堆")
	if !fire.Object || !fire.PurgeOnHit {
		t.Fatalf("第三关火堆 object=%v purge=%v want true/true", fire.Object, fire.PurgeOnHit)
	}
}

// TestBdqs_PortalNeedsSnowballs：营门传送阵在推完雪球 + 号令之前不解锁。
func TestBdqs_PortalNeedsSnowballs(t *testing.T) {
	f := bdqsFixture(t)
	f.flow.advanceQuestTo(1, "冰冻岐山", "sj_bdqsM0021")
	scene := f.flow.stageSceneOf("冰冻岐山")

	cp := f.flowData.Copy("冰冻岐山")
	if cp == nil || len(cp.Portals) != 1 {
		t.Fatalf("冰冻岐山传送阵=%v want 1 个", cp)
	}
	portal := cp.Portals[0]
	if portal.UnlockAfter != "sj_bdqsM0021" {
		t.Fatalf("传送阵 unlock_after=%q want sj_bdqsM0021", portal.UnlockAfter)
	}

	// 雪球没推完：站在营门前不该被传走（传送走 EnterScene 换位，不是 30 move）。
	// f.scenes 里已有进本时 3 条入场记录，只能比较"调用前后是否新增"。
	base := len(f.scenes)
	f.flow.OnStageMove(1, scene, portal.From.X, portal.From.Y)
	if len(f.scenes) != base {
		t.Fatalf("未解锁的传送阵不应移动玩家: %+v", f.scenes[base:])
	}

	node := bdqsNode(t, f, "sj_bdqsM0021")
	ids := bdqsIDs(t, f, "sj_bdqsM0021")
	if len(ids) != 4 {
		t.Fatalf("雪球节点实体数=%d want 4（3 雪球 + 号令）", len(ids))
	}
	for i := 0; i < 3; i++ {
		if node.Entities[i].Action != fs2server.ShajieEntityKill {
			t.Fatalf("雪球 %s action=%q want kill（推下去）", node.Entities[i].Key, node.Entities[i].Action)
		}
		if !f.flow.OnStageEntityAction(1, ids[i], fs2server.ShajieEntityKill) {
			t.Fatalf("推第 %d 堆雪球应被处理", i+1)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0021" {
		t.Fatalf("只推雪球不应完成节点（还要听号令）: %+v ok=%v", q, ok)
	}
	if !f.flow.OnStageEntityAction(1, ids[3], fs2server.ShajieEntityTalk) {
		t.Fatal("听号令应被处理")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM003" {
		t.Fatalf("推完雪球听号令应到鲁雄: %+v ok=%v", q, ok)
	}

	// 解锁后再站到营门 → 被送到门内。
	base = len(f.scenes)
	f.flow.OnStageMove(1, scene, portal.From.X, portal.From.Y)
	if len(f.scenes) == base {
		t.Fatal("撞开营门后应把玩家送到门内")
	}
	last := f.scenes[len(f.scenes)-1]
	if int32(last.x) != portal.To.X || int32(last.y) != portal.To.Y {
		t.Fatalf("传送目标=(%d,%d) want (%d,%d)", last.x, last.y, portal.To.X, portal.To.Y)
	}
}

// TestBdqs_FullChainClears：9 节点按 strict_order 走完整链 → 三关结算 + 通关成就。
func TestBdqs_FullChainClears(t *testing.T) {
	f := bdqsFixture(t)

	// 前半段：对话 → 第一关 → 火符解印 → 冰原（全做）→ 救百姓。
	for _, id := range bdqsIDs(t, f, "sj_bdqsM0000") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话姜子牙失败 id=%d", id)
		}
	}
	for _, id := range bdqsIDs(t, f, "sj_bdqsM0002") {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk) {
			t.Fatalf("对话少年士兵失败 id=%d", id)
		}
	}
	if !f.flow.StartBossFight(1, "费仲尤浑") {
		t.Fatal("第一关开战失败")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}

	// 火符解印：三个符印各打一次（作用点就近匹配，站到最近的符印旁）。
	node := bdqsNode(t, f, "sj_bdqsM0011")
	if node.ItemUse == nil || len(node.ItemUse.Tools) != 1 {
		t.Fatalf("解印节点 item_use 配置=%+v", node.ItemUse)
	}
	tool := node.ItemUse.Tools[0]
	if tool.Item != "RW01140" || len(tool.Targets) != 3 {
		t.Fatalf("解印工具=%q 作用点=%d want RW01140/3", tool.Item, len(tool.Targets))
	}
	st := f.w.ByUID(1).State
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	st.ItemInst["RW01140"] = 9101
	for _, tg := range tool.Targets {
		st.PosX, st.PosY = tg.X, tg.Y
		f.flow.OnItemUse(f.w.ByUID(1), 9101)
		t.Logf("解印 %s 后 items=%+v", tg.Key, st.Items)
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0012" {
		t.Fatalf("三个符印解完应到冰原: %+v ok=%v", q, ok)
	}

	// 冰原：水符冻 8 商兵。
	if st.ItemInst == nil {
		st.ItemInst = map[string]uint32{}
	}
	st.ItemInst["RW01141"] = 9102
	if st.Items == nil {
		st.Items = map[string]uint32{}
	}
	st.Items["RW01141"] = 1
	ids := bdqsIDs(t, f, "sj_bdqsM0012")
	for i := 0; i < 8; i++ {
		if !f.flow.OnStageEntityAction(1, ids[i], fs2server.ShajieEntityKill) {
			t.Fatalf("冻第 %d 只商兵失败", i+1)
		}
	}
	if !f.flow.OnStageEntityAction(1, ids[8], fs2server.ShajieEntityTalk) {
		t.Fatal("对话蛛网洞口失败")
	}

	// 救百姓：火符救 4 人。
	ids = bdqsIDs(t, f, "sj_bdqsM0013")
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_bdqsM0013" {
		t.Fatalf("冰原清完应到救百姓: %+v ok=%v", q, ok)
	}
	t.Logf("救百姓前 items=%+v counters=%+v entities=%v",
		st.Items, st.ShajieCounters, ids)
	for i := 0; i < 4; i++ {
		if !f.flow.OnStageEntityAction(1, ids[i], fs2server.ShajieEntityTalk) {
			t.Fatalf("救第 %d 个百姓失败", i+1)
		}
	}
	if !f.flow.OnStageEntityAction(1, ids[4], fs2server.ShajieEntityTalk) {
		t.Fatal("对话少年士兵失败")
	}

	// 第二关：蜘蛛精。
	if !f.flow.StartBossFight(1, "蜘蛛精") {
		t.Fatal("第二关开战失败")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}

	// 推雪球 + 听号令。
	ids = bdqsIDs(t, f, "sj_bdqsM0021")
	for i := 0; i < 3; i++ {
		if !f.flow.OnStageEntityAction(1, ids[i], fs2server.ShajieEntityKill) {
			t.Fatalf("推第 %d 堆雪球失败", i+1)
		}
	}
	if !f.flow.OnStageEntityAction(1, ids[3], fs2server.ShajieEntityTalk) {
		t.Fatal("听号令失败")
	}

	// 第三关：鲁雄。
	if !f.flow.StartBossFight(1, "鲁雄") {
		t.Fatal("第三关开战失败")
	}
	for _, uid := range []uint32{1, 2, 3} {
		f.flow.FinishRun(uid, fs2server.FightResult{Win: true})
	}

	// 整链收尾：主表三关经验按难度逐关累加，普通合计 60000×2+90000=210000。
	// 逐关结算写在 ShajieExpGranted，整链结算（652）后清零记账，所以这里看钩子累计。
	if f.grant == 0 {
		t.Fatal("通关未发经验")
	}
	for _, uid := range []uint32{1, 2, 3} {
		a := f.w.ByUID(uid)
		if a.State.ShajieCounters["bdqs_soldier_frozen"] != 8 ||
			a.State.ShajieCounters["bdqs_civil_saved"] != 4 {
			t.Fatalf("uid=%d 完美通关计数=%+v want soldier8/civil4", uid, a.State.ShajieCounters)
		}
	}
}
