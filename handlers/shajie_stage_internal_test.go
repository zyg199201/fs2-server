package handlers

import (
	"testing"
	"time"

	"fs2server"
)

// shajie_stage_internal_test.go —— P1 任务链阶段引擎守卫。
// 覆盖：追踪 targets、动态实体生成/撤回、逐步推进、战斗失败可重试、
// 307 攻击指令、reach 区域到达、队伍同步、M009 自动收尾（任务栏不残留）。

// stageFixture 进入午门法场并返回 fixture（队伍 1/2/3 已确认投票）。
func stageFixture(t *testing.T) *flowFixture {
	t.Helper()
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 102)
	f.vm.SetSelection(f.teamID, 1, "普通")
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatal("午门法场进本失败")
	}
	return f
}

// stageIDs 返回某任务节点全部实体的实体 id（按节点内下标）。
func stageIDs(t *testing.T, f *flowFixture, quest string) []int32 {
	t.Helper()
	node, _, ok := f.flowData.Node("午门法场", quest)
	if !ok {
		t.Fatalf("阶段配置缺任务 %s", quest)
	}
	scene := f.flow.stageSceneOf("午门法场")
	ids := make([]int32, 0, len(node.Entities))
	for i := range node.Entities {
		ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
	}
	return ids
}

// driveEntityIDs 取节点里 action=drive 的实体 id（M006 含一个点击乔装的 talk 实体，需排除）。
func driveEntityIDs(node fs2server.ShajieFlowNode, scene int32) []int32 {
	ids := make([]int32, 0, len(node.Entities))
	for i, e := range node.Entities {
		if e.Action == fs2server.ShajieEntityDrive {
			ids = append(ids, fs2server.ShajieStageEntityID(scene, i))
		}
	}
	return ids
}

func containsID(ids []int32, want int32) bool {
	for _, id := range ids {
		if id == want {
			return true
		}
	}
	return false
}

// goUpCityTower 走城门下的坐标传送点（M004 的通路，数据驱动取触发区坐标）：
// 全队被送上城楼，同时完成 M004 的 reach 判定。
func goUpCityTower(t *testing.T, f *flowFixture) {
	t.Helper()
	portals := f.flow.Flow.Portals("午门法场")
	if len(portals) == 0 {
		t.Fatal("午门法场应配置城门传送点")
	}
	up := portals[0]
	f.flow.OnStageMove(1, f.flow.stageSceneOf("午门法场"), up.From.X, up.From.Y)
}

// TestShajieStage_TrackTargetsNotEmpty：每个节点入栏时追踪栏必须带 targets，
// 否则玩家无法自动寻路到当前目标。
func TestShajieStage_TrackTargetsNotEmpty(t *testing.T) {
	f := stageFixture(t)
	if len(f.questTargets) == 0 {
		t.Fatal("进本入栏未带追踪目标")
	}
	last := f.questTargets[len(f.questTargets)-1]
	if len(last) == 0 {
		t.Fatal("M001 追踪目标为空")
	}
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	if len(last) != len(node.Entities) {
		t.Fatalf("M001 追踪目标数=%d want %d", len(last), len(node.Entities))
	}
	if last[0].SceneID != f.flow.stageSceneOf("午门法场") || last[0].X != node.Entities[0].X {
		t.Fatalf("追踪目标坐标错误: %+v", last[0])
	}
	// boss / reach 节点同样要有目标（推进过程中逐个校验）。
	for _, quest := range []string{"sj_wmfcM004", "sj_wmfcM005", "sj_wmfcM007", "sj_wmfcM008"} {
		if got := f.flow.trackTargets("午门法场", quest); len(got) == 0 {
			t.Fatalf("任务 %s 追踪目标为空", quest)
		}
	}
}

// TestShajieStage_InteractAllFightAndTalk：M001 实体战斗逐步推进、失败可重试、
// 节点完成时全队同步；M002 对话节点同样逐步推进。
func TestShajieStage_InteractAllFightAndTalk(t *testing.T) {
	f := stageFixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	// 进图后生成 M001 的 3 个线人 + 巡逻刍狗（明雷怪，不挂菜单）。
	f.flow.OnStageSceneEntered(1, scene)
	ids := stageIDs(t, f, "sj_wmfcM001")
	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	want := len(node.Entities) + len(node.Patrols)
	if len(f.pushed[1]) != want {
		t.Fatalf("M001 推送实体数=%d want %d", len(f.pushed[1]), want)
	}
	dogs := 0
	for _, e := range f.pushed[1] {
		if e.NoMenu {
			dogs++
		}
	}
	if dogs != len(node.Patrols) {
		t.Fatalf("巡逻刍狗数=%d want %d", dogs, len(node.Patrols))
	}

	// 第一只：开战 → 失败不推进、实体保留。
	if !f.flow.OnStageEntityAction(1, ids[0], fs2server.ShajieEntityFight) {
		t.Fatal("点击线人应开战")
	}
	if !f.flow.FinishStageFight(1, false) {
		t.Fatal("实体战斗应归阶段引擎结算")
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM001" {
		t.Fatalf("战斗失败不应推进节点: %+v ok=%v", q, ok)
	}
	if containsID(f.removed[1], ids[0]) {
		t.Fatal("战斗失败不应撤掉实体")
	}

	// 三只全部打赢 → 节点完成，全队（1/2/3）一起推进到 M002。
	for _, id := range ids {
		if !f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight) {
			t.Fatalf("点击实体 %d 应开战", id)
		}
		if !f.flow.FinishStageFight(1, true) {
			t.Fatalf("实体 %d 战斗应归阶段引擎结算", id)
		}
	}
	for _, uid := range []uint32{1, 2, 3} {
		if q, ok := f.flow.currentQuest(uid); !ok || q.ID != "sj_wmfcM003" {
			t.Fatalf("uid=%d 应同步推进到 M003（M002 auto）: %+v ok=%v", uid, q, ok)
		}
	}
	for _, id := range ids {
		if !containsID(f.removed[2], id) {
			t.Fatalf("队友 uid=2 应同步撤掉实体 %d", id)
		}
	}

	// M002 已改为 auto：解救完线人后立即自动完成，直接进入 M003（上城门战斗）。
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM003" {
		t.Fatalf("M002 自动完成后应入栏 M003: %+v ok=%v", q, ok)
	}
}

// TestShajieStage_ReachAndKillNpc：M004 区域到达推进；M006 刑场官兵可被 307 攻击指令赶走。
func TestShajieStage_ReachAndKillNpc(t *testing.T) {
	f := stageFixture(t)
	scene := f.flow.stageSceneOf("午门法场")

	// M001：三个线人全部战胜。
	for _, id := range stageIDs(t, f, "sj_wmfcM001") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight)
		f.flow.FinishStageFight(1, true)
	}
	// M002：对话。
	for _, id := range stageIDs(t, f, "sj_wmfcM002") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk)
	}
	// M003：战胜守城官兵。
	for _, id := range stageIDs(t, f, "sj_wmfcM003") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight)
		f.flow.FinishStageFight(1, true)
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM004" {
		t.Fatalf("应推进到 M004: %+v ok=%v", q, ok)
	}
	// 区域外不推进，走上城门传送点后传送到城楼并推进到 M005。
	f.flow.OnStageMove(1, scene, 28, 159)
	if q, _ := f.flow.currentQuest(1); q.ID != "sj_wmfcM004" {
		t.Fatalf("区域外不应推进: %+v", q)
	}
	goUpCityTower(t, f)
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM005" {
		t.Fatalf("到达城楼应推进到 M005: %+v ok=%v", q, ok)
	}

	// M005 BOSS 战胜利 → 入栏 M006，刑场官兵可用 307 攻击指令驱赶。
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点白眼娘应开战")
	}
	if f.flow.FinishStageFight(1, true) {
		t.Fatal("BOSS 战不应归阶段引擎结算")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM006" {
		t.Fatalf("BOSS 胜利后应入栏 M006: %+v ok=%v", q, ok)
	}
	m6node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM006")
	driveIDs := driveEntityIDs(m6node, f.flow.stageSceneOf("午门法场"))
	for _, id := range driveIDs {
		if !f.flow.OnStageKillNPC(1, id) {
			t.Fatalf("307 攻击指令应赶走官兵 %d", id)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM007" {
		t.Fatalf("赶走全部官兵应推进到 M007: %+v ok=%v", q, ok)
	}
	// 已处理的实体再收 307 必须忽略（幂等）。
	if f.flow.OnStageKillNPC(1, driveIDs[0]) {
		t.Fatal("已处理的实体不应重复处理")
	}
}

// TestShajieStage_AltAStartsEntityFight：ALT+A 攻击指令（307）打 fight 实体
// （线人/守城官兵）应与点击菜单「挑战」等效开战（设计方案 §5.1 两种交互都可用）。
func TestShajieStage_AltAStartsEntityFight(t *testing.T) {
	f := stageFixture(t)
	ids := stageIDs(t, f, "sj_wmfcM001")
	// 未乔装时 307 打 talk 实体不生效（动作不匹配），打 fight 实体开战。
	if !f.flow.OnStageKillNPC(1, ids[0]) {
		t.Fatal("307 打 fight 实体（线人）应开战")
	}
	if len(f.parts) == 0 {
		t.Fatal("307 打线人应触发 StartFight")
	}
	// 战斗中再打第二只：拒绝（防重复开战）。
	if f.flow.OnStageKillNPC(1, ids[1]) {
		t.Fatal("战斗中 307 打第二只不应开战")
	}
	// 战斗结束（失败不推进）→ 可再次 307 开战。
	if !f.flow.FinishStageFight(1, false) {
		t.Fatal("实体战斗应归阶段引擎结算")
	}
	f.parts = nil
	if !f.flow.OnStageKillNPC(1, ids[1]) {
		t.Fatal("战斗结束后 307 打第二只应开战")
	}
	f.flow.FinishStageFight(1, true)
	// 第三只同样 307 打完。
	if !f.flow.OnStageKillNPC(1, ids[2]) {
		t.Fatal("307 打第三只应开战")
	}
	f.flow.FinishStageFight(1, true)
	// 第一只首战失败未解救：重打并胜利 → 三只全清，节点完成（M002 auto，直接 M003）。
	f.parts = nil
	if !f.flow.OnStageKillNPC(1, ids[0]) {
		t.Fatal("首战失败的线人应可再次 307 开战")
	}
	f.flow.FinishStageFight(1, true)
	for _, uid := range []uint32{1, 2, 3} {
		if q, ok := f.flow.currentQuest(uid); !ok || q.ID != "sj_wmfcM003" {
			t.Fatalf("uid=%d 全部解救后应推进到 M003: %+v ok=%v", uid, q, ok)
		}
	}
	// 节点推进后用未知实体 id：忽略（M003 只有 shoucheng_1，不认旧编号）。
	if f.flow.OnStageKillNPC(1, 9999) {
		t.Fatal("节点推进后未知实体 id 不应被 307 开战")
	}
}

// TestShajieStage_AutoFinishNoResidual：走完整条链后 M009 自动完成，
// 任务栏与存档 QuestID 都不得残留。
func TestShajieStage_AutoFinishNoResidual(t *testing.T) {
	f := stageFixture(t)
	scene := f.flow.stageSceneOf("午门法场")

	for _, id := range stageIDs(t, f, "sj_wmfcM001") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight)
		f.flow.FinishStageFight(1, true)
	}
	for _, id := range stageIDs(t, f, "sj_wmfcM002") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk)
	}
	for _, id := range stageIDs(t, f, "sj_wmfcM003") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight)
		f.flow.FinishStageFight(1, true)
	}
	goUpCityTower(t, f)
	if !f.flow.StartBossFight(1, "白眼娘") {
		t.Fatal("点白眼娘应开战")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})
	for _, id := range stageIDs(t, f, "sj_wmfcM006") {
		f.flow.OnStageKillNPC(1, id)
	}
	n7, _, _ := f.flowData.Node("午门法场", "sj_wmfcM007")
	f.flow.OnStageMove(1, scene, n7.Area.X, n7.Area.Y)
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM008" {
		t.Fatalf("应推进到 M008: %+v ok=%v", q, ok)
	}
	if !f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("点监斩官应开战")
	}
	f.flow.FinishRun(1, fs2server.FightResult{Win: true})

	// M009「取消变身」自动完成：任务栏与存档都不残留。
	if _, ok := f.flow.currentQuest(1); ok {
		t.Fatal("整链完成后任务栏不应残留节点")
	}
	if !containsString(f.questFinishes, "sj_wmfcM009") {
		t.Fatalf("M009 应被自动完成: %v", f.questFinishes)
	}
	a := f.w.ByUID(1)
	if a.State.QuestID != "" {
		t.Fatalf("整链完成后存档 QuestID 应清空，实得 %q", a.State.QuestID)
	}
}

// TestShajieStage_CityGatePortalAndGuardFight：城门传送阵是**坐标触发**而不是 NPC。
//   - M003 只有一个「上城门」战斗实体，一场战斗的编成是两名守城官兵形象；
//   - M003 完成前传送点不生效；
//   - 走到城门下触发区 → 全队传到城楼并完成 M004；
//   - 落点不会立刻被传回（latch）；离开触发区后再回来可下城门。
func TestShajieStage_CityGatePortalAndGuardFight(t *testing.T) {
	f := stageFixture(t)
	scene := f.flow.stageSceneOf("午门法场")

	// 数据口径：一场战斗、两个守城官兵形象、菜单「上城门」。
	n3, _, _ := f.flowData.Node("午门法场", "sj_wmfcM003")
	if len(n3.Entities) != 1 {
		t.Fatalf("M003 实体数=%d want 1（一场战斗解锁传送阵）", len(n3.Entities))
	}
	if n3.Entities[0].Menu != "上城门" {
		t.Fatalf("M003 菜单文案=%q want 上城门", n3.Entities[0].Menu)
	}
	fight, ok := f.flowData.Fight("午门法场", "sj_wmfcM003")
	if !ok || len(fight.Units) != 2 {
		t.Fatalf("M003 编成=%+v ok=%v want 2 名守城官兵", fight, ok)
	}
	for _, u := range fight.Units {
		if u.Shape != 32009 {
			t.Fatalf("M003 单位 %q 形象=%d want 32009（守城官兵）", u.Name, u.Shape)
		}
	}

	// M003 完成前：走到城门下也不传送（防止进本/前期误触发跳关）。
	portals := f.flow.Flow.Portals("午门法场")
	if len(portals) != 2 {
		t.Fatalf("城门传送点=%d want 2（上下双向）", len(portals))
	}
	up, down := portals[0], portals[1]
	f.scenes = nil
	f.flow.OnStageMove(1, scene, up.From.X, up.From.Y)
	if len(f.scenes) != 0 {
		t.Fatalf("M003 未完成时不应传送，实得 %v", f.scenes)
	}

	// 推进到 M004。
	for _, id := range stageIDs(t, f, "sj_wmfcM001") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityFight)
		f.flow.FinishStageFight(1, true)
	}
	for _, id := range stageIDs(t, f, "sj_wmfcM002") {
		f.flow.OnStageEntityAction(1, id, fs2server.ShajieEntityTalk)
	}
	if !f.flow.OnStageEntityAction(1, stageIDs(t, f, "sj_wmfcM003")[0], fs2server.ShajieEntityFight) {
		t.Fatal("点击守城官兵（上城门）应开战")
	}
	if len(f.enemies) != 2 {
		t.Fatalf("守城官兵战敌方数=%d want 2", len(f.enemies))
	}
	f.flow.FinishStageFight(1, true)
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM004" {
		t.Fatalf("一场战斗后应推进到 M004: %+v ok=%v", q, ok)
	}

	// 走上城门：全队三人一起传到城楼，并直接完成 M004。
	f.scenes = nil
	f.flow.OnStageMove(1, scene, up.From.X, up.From.Y)
	if len(f.scenes) != 3 {
		t.Fatalf("全队应被传送，实得 %d 次 %v", len(f.scenes), f.scenes)
	}
	for _, s := range f.scenes {
		if s.scene != uint32(scene) || s.x != uint32(up.To.X) || s.y != uint32(up.To.Y) {
			t.Fatalf("传送落点错误: %+v want (%d,%d)", s, up.To.X, up.To.Y)
		}
	}
	if q, ok := f.flow.currentQuest(1); !ok || q.ID != "sj_wmfcM005" {
		t.Fatalf("上传城楼应完成 M004 并进入 M005: %+v ok=%v", q, ok)
	}

	// 落点再发移动帧：latch 生效，不应被对向传送点立刻传回。
	f.scenes = nil
	f.flow.OnStageMove(1, scene, up.To.X, up.To.Y)
	if len(f.scenes) != 0 {
		t.Fatalf("落点不应立刻被传回，实得 %v", f.scenes)
	}

	// 离开触发区后再回来：下城门需站定 stay_sec 秒才生效（走动路过不误触）。
	now := time.Unix(1700000000, 0)
	f.flow.now = func() time.Time { return now }
	f.flow.OnStageMove(1, scene, up.To.X, up.To.Y+10)
	f.scenes = nil
	f.flow.OnStageMove(1, scene, down.From.X, down.From.Y)
	if len(f.scenes) != 0 {
		t.Fatalf("刚进入下城门触发区不应立即传送，实得 %v", f.scenes)
	}
	now = now.Add(3 * time.Second)
	f.flow.OnStageMove(1, scene, down.From.X, down.From.Y)
	if len(f.scenes) != 3 {
		t.Fatalf("下城门应全队传送，实得 %d 次", len(f.scenes))
	}
	if f.scenes[0].x != uint32(down.To.X) || f.scenes[0].y != uint32(down.To.Y) {
		t.Fatalf("下城门落点错误: %+v want (%d,%d)", f.scenes[0], down.To.X, down.To.Y)
	}
	// 下城落点不在上城门触发区：走回城门口可再次上城（不会卡死在城下）。
	f.scenes = nil
	f.flow.OnStageMove(1, scene, down.To.X, down.To.Y)
	if len(f.scenes) != 0 {
		t.Fatalf("下城落点不应立刻触发上城，实得 %v", f.scenes)
	}
	f.flow.OnStageMove(1, scene, up.From.X, up.From.Y)
	if len(f.scenes) != 3 {
		t.Fatalf("走回城门口应能再次上城，实得 %d 次", len(f.scenes))
	}
}

// TestShajieStage_AutoFightByProximity：实体渲染不到时（被俘线人），走进
// auto_fight_radius 即等同点击「解救」开战；失败后同点重发移动帧有冷却，
// 冷却结束可再触发。
func TestShajieStage_AutoFightByProximity(t *testing.T) {
	f := stageFixture(t)
	scene := f.flow.stageSceneOf("午门法场")
	f.flow.now = func() time.Time { return time.Unix(1700000000, 0) }
	f.flow.OnStageSceneEntered(1, scene)

	node, _, _ := f.flowData.Node("午门法场", "sj_wmfcM001")
	ent := node.Entities[0]
	if ent.AutoFightRadius <= 0 {
		t.Fatal("被俘线人应配置 auto_fight_radius")
	}
	// 进本入口附近（远离线人与刍狗）：不触发。
	f.flow.OnStageMove(1, scene, 28, 159)
	if len(f.parts) != 0 {
		t.Fatalf("远处不应开战，实得 participants=%v", f.parts)
	}
	// 走进线人自动触发半径：开战。
	f.flow.OnStageMove(1, scene, ent.X, ent.Y)
	if len(f.parts) == 0 {
		t.Fatal("走进线人触发半径应自动开战")
	}
	// 失败后原地重发移动帧：冷却内不重复开战。
	if !f.flow.FinishStageFight(1, false) {
		t.Fatal("实体战斗应归阶段引擎结算")
	}
	f.parts = nil
	f.flow.OnStageMove(1, scene, ent.X, ent.Y)
	if len(f.parts) != 0 {
		t.Fatal("冷却内不应重复开战")
	}
	// 冷却结束后可再触发（实体未被清除，可重试）。
	f.flow.now = func() time.Time { return time.Unix(1700000010, 0) }
	f.flow.OnStageMove(1, scene, ent.X, ent.Y)
	if len(f.parts) == 0 {
		t.Fatal("冷却结束后应可再次开战")
	}
}
