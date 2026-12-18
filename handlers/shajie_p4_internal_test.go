package handlers

import (
	"encoding/binary"
	shajiepkg "fs2server/internal/shajie"
	"testing"
	"time"

	"fs2server"
	"fs2server/internal/protocol"
)

// shajie_p4_internal_test.go —— P4 成就与 stats 守卫。
// 覆盖：成就数据层（权威字段 + 难度门槛 A17）、整链类成就判定（2007/2008/2009 +
// 31026/31027/31028/31029）、战斗内成就判定（31030/31031/31032）、516/517/520/522
// 下发与 523/525 C2S。判定口径全部按 shajie_achievement_data.json 的 trigger 走，
// Go 侧不写死成就 id（测试里出现的 id 只是取数据的索引）。

// p4Fixture 进入午门法场（普通难度）并接好成就配置。
func p4Fixture(t *testing.T) *flowFixture {
	t.Helper()
	return p4FixtureDiff(t, "普通")
}

// p4FixtureDiff 按指定难度进本并接好成就配置。
func p4FixtureDiff(t *testing.T, difficulty string) *flowFixture {
	t.Helper()
	ach, err := shajiepkg.LoadShajieAchievementData()
	if err != nil {
		t.Fatalf("加载成就表: %v", err)
	}
	f := newFlowFixture(t)
	f.startConfirmedVote(t)
	f.vm.SetCopyName(f.teamID, "午门法场")
	f.vm.SetCopyID(f.teamID, 102)
	f.vm.SetSelection(f.teamID, 1, difficulty)
	f.flow.Achievements = ach
	// 固定时钟：赶官兵时间戳可控（31028 同一秒 / 31029 首尾 20 秒）。
	f.flow.now = func() time.Time { return time.Unix(1700000000, 0) }
	if !f.flow.EnterCopy(f.teamID, 1) {
		t.Fatalf("%s 难度进本失败", difficulty)
	}
	return f
}

// p4ClearChain 把任务链从 M001 推到「监斩官战已打完」，第二关用 r2 结算。
func p4ClearChain(t *testing.T, f *flowFixture, r2 fs2server.FightResult) {
	t.Helper()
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
	if !f.flow.StartBossFight(1, "监斩官") {
		t.Fatal("点监斩官应开战")
	}
	f.flow.FinishRun(1, r2)
}

// p4DrainFrames 抽干 actor.Out，按 pid 归类解包结果（多条同 pid 帧按序追加）。
func p4DrainFrames(t *testing.T, cfg *proto.RpcConfig, a *fs2server.PlayerActor) map[int][][]interface{} {
	t.Helper()
	out := map[int][][]interface{}{}
	deadline := time.After(300 * time.Millisecond)
	for {
		select {
		case frame := <-a.Out:
			pid := int(binary.LittleEndian.Uint32(frame[:4]))
			pak, err := proto.ParseFPacket(frame)
			if err != nil {
				t.Fatalf("ParseFPacket(pid=%d): %v", pid, err)
			}
			got, err := proto.UnpackCall(cfg, pid, pak)
			if err != nil {
				t.Fatalf("UnpackCall(pid=%d): %v", pid, err)
			}
			out[pid] = append(out[pid], got)
		case <-deadline:
			return out
		}
	}
}

// p4AchByID 从配置里按成就 id 取条目（测试索引用，不参与分支判断）。
func p4AchByID(t *testing.T, f *flowFixture, id int32) shajiepkg.ShajieAchievement {
	t.Helper()
	cp := f.flow.Achievements.Copy("午门法场")
	if cp == nil {
		t.Fatal("成就配置缺午门法场")
	}
	for _, a := range cp.All() {
		if a.ID == id {
			return a
		}
	}
	t.Fatalf("成就配置缺 id=%d", id)
	return shajiepkg.ShajieAchievement{}
}

// TestP4_AchievementDataGuard：成就条目字段与客户端权威表一致，难度门槛按 A17。
func TestP4_AchievementDataGuard(t *testing.T) {
	ach, err := shajiepkg.LoadShajieAchievementData()
	if err != nil {
		t.Fatalf("加载成就表: %v", err)
	}
	cp := ach.Copy("午门法场")
	if cp == nil {
		t.Fatal("成就配置缺午门法场")
	}
	if len(cp.All()) != 10 {
		t.Fatalf("成就条数=%d want 10（31007~31009 + 31026~31032）", len(cp.All()))
	}
	if cp.Category != "杀劫" {
		t.Fatalf("顶层分类=%q want 杀劫", cp.Category)
	}
	for _, a := range cp.All() {
		if a.StatsLimit != 1 || a.Point != 10 || a.Category != "杀劫" || a.Type != "午门法场" {
			t.Fatalf("成就 %d 权威字段错误: statslimit=%d point=%d category=%q type=%q",
				a.ID, a.StatsLimit, a.Point, a.Category, a.Type)
		}
	}
	// A3/A12：31027 按成就表 7；A12：31029 按成就表 20 秒。
	if got := p4AchByID(t, &flowFixture{flow: &ShajieFlow{Achievements: ach}}, 31027); got.Count != 7 {
		t.Fatalf("31027 count=%d want 7", got.Count)
	}
	if got := p4AchByID(t, &flowFixture{flow: &ShajieFlow{Achievements: ach}}, 31029); got.WindowSec != 20 {
		t.Fatalf("31029 window_sec=%d want 20", got.WindowSec)
	}
	// A17：隐藏难度门槛只在困难/神话的 5 条；31028/31029 无门槛。
	gated := map[int32]bool{31026: true, 31027: true, 31030: true, 31031: true, 31032: true}
	for _, a := range cp.All() {
		if gated[a.ID] {
			if len(a.Difficulties) != 2 || !a.AllowsDifficulty("困难") || !a.AllowsDifficulty("神话") || a.AllowsDifficulty("普通") {
				t.Fatalf("成就 %d 应只在困难/神话计数: %v", a.ID, a.Difficulties)
			}
			continue
		}
		if a.ID == 31028 || a.ID == 31029 {
			if len(a.Difficulties) != 0 {
				t.Fatalf("成就 %d 不应有难度门槛: %v", a.ID, a.Difficulties)
			}
		}
	}
}

// TestP4_CopyClearNormalDifficulty：普通难度整链完成 → 2007 达成；难度门槛外的
// 31026/31027 不达成；无门槛的 31028/31029 按赶官兵记录判定。
func TestP4_CopyClearNormalDifficulty(t *testing.T) {
	f := p4Fixture(t)
	st := f.w.ByUID(1).State
	st.ShajieDogSpotted = false
	st.ShajieCraftKills = 7
	// 赶官兵时间戳由真实驱赶流程记录（固定时钟下 6 名官兵同一秒被赶走）。

	p4ClearChain(t, f, fs2server.FightResult{Win: true})

	done := f.w.ByUID(1).State.AchieveDone
	if _, ok := done[31007]; !ok {
		t.Fatal("普通难度整链完成应达成 31007")
	}
	if _, ok := done[31008]; ok {
		t.Fatal("普通难度不应达成困难成就 31008")
	}
	for _, id := range []int32{31026, 31027} {
		if _, ok := done[id]; ok {
			t.Fatalf("成就 %d 有难度门槛，普通难度不应达成", id)
		}
	}
	for _, id := range []int32{31028, 31029} {
		if _, ok := done[id]; !ok {
			t.Fatalf("成就 %d 无难度门槛且条件满足，应达成", id)
		}
	}
	if got := f.w.ByUID(1).State.AchieveStats[2007]; got != 1 {
		t.Fatalf("stats 2007=%d want 1", got)
	}
}

// TestP4_CopyClearHardDifficulty：困难难度下完成类 + 避开刍狗 + 工匠 7 连杀全部达成；
// 撞见刍狗 / 工匠数不足 / 赶官兵超时则不达成。
func TestP4_CopyClearHardDifficulty(t *testing.T) {
	f := p4FixtureDiff(t, "困难")
	st := f.w.ByUID(1).State
	st.ShajieDogSpotted = false
	st.ShajieCraftKills = 7
	p4ClearChain(t, f, fs2server.FightResult{Win: true})

	done := f.w.ByUID(1).State.AchieveDone
	for _, id := range []int32{31008, 31026, 31027, 31028, 31029} {
		if _, ok := done[id]; !ok {
			t.Fatalf("困难难度应达成成就 %d", id)
		}
	}
	if _, ok := done[31009]; ok {
		t.Fatal("困难难度不应达成神话成就 31009")
	}

	// 反例（直接判整链类成就，不跑流程）：撞见刍狗 / 工匠只杀 3 个 / 赶官兵跨度 30 秒
	// → 三条都不达成。
	g := p4FixtureDiff(t, "困难")
	gs := g.w.ByUID(1).State
	gs.ShajieDogSpotted = true
	gs.ShajieCraftKills = 3
	gs.ShajieDriveTimes = []int64{300, 301, 302, 310, 320, 330}
	g.flow.judgeCopyAchievements(1, "午门法场", "困难")
	gdone := g.w.ByUID(1).State.AchieveDone
	for _, id := range []int32{31026, 31027, 31029} {
		if _, ok := gdone[id]; ok {
			t.Fatalf("条件不满足时成就 %d 不应达成", id)
		}
	}
}

// TestP4_FightAchievements：战斗内成就按 FightResult 的敌方结算快照判定。
func TestP4_FightAchievements(t *testing.T) {
	f := p4Fixture(t)
	// 两个小宝同回合死亡 + 刽子手未变身死亡 → 31030/31031 达成；敌方全灭后
	// 殿下死亡（判负局）→ 31032 达成。
	r := fs2server.FightResult{
		Win:           false,
		ProtectedDied: true,
		Enemies: []fs2server.EnemyFightStat{
			{Name: "白眼娘", Dead: true, DeathTurn: 3},
			{Name: "小宝", Dead: true, DeathTurn: 2},
			{Name: "小宝", Dead: true, DeathTurn: 2},
			{Name: "监斩官", Dead: true, DeathTurn: 4},
			{Name: "刽子手", Dead: true, DeathTurn: 4, Transformed: false},
			{Name: "殿下", Protected: true, Dead: true, DeathTurn: 5},
			{Name: "殿下", Protected: true, Dead: true, DeathTurn: 5},
		},
	}
	f.flow.judgeFightAchievements(1, "午门法场", "困难", r)
	done := f.w.ByUID(1).State.AchieveDone
	for _, id := range []int32{31030, 31031, 31032} {
		if _, ok := done[id]; !ok {
			t.Fatalf("条件满足时应达成战斗成就 %d", id)
		}
	}

	// 反例：小宝不同回合、刽子手已变身、殿下死亡时监斩官仍存活。
	g := p4Fixture(t)
	bad := fs2server.FightResult{
		Win:           false,
		ProtectedDied: true,
		Enemies: []fs2server.EnemyFightStat{
			{Name: "小宝", Dead: true, DeathTurn: 2},
			{Name: "小宝", Dead: true, DeathTurn: 3},
			{Name: "监斩官", Dead: false},
			{Name: "刽子手", Dead: true, DeathTurn: 4, Transformed: true},
			{Name: "殿下", Protected: true, Dead: true, DeathTurn: 5},
		},
	}
	g.flow.judgeFightAchievements(1, "午门法场", "困难", bad)
	for _, id := range []int32{31030, 31031, 31032} {
		if _, ok := g.w.ByUID(1).State.AchieveDone[id]; ok {
			t.Fatalf("条件不满足时战斗成就 %d 不应达成", id)
		}
	}

	// 难度门槛：普通难度下三条都不计（A17）。
	h := p4Fixture(t)
	h.flow.judgeFightAchievements(1, "午门法场", "普通", r)
	for _, id := range []int32{31030, 31031, 31032} {
		if _, ok := h.w.ByUID(1).State.AchieveDone[id]; ok {
			t.Fatalf("普通难度不应计战斗成就 %d", id)
		}
	}
}

// TestP4_SendAchievements_517_522：登录补发 517（uid/point/achievedata_t）+ 522。
func TestP4_SendAchievements_517_522(t *testing.T) {
	f := p4Fixture(t)
	a := f.w.ByUID(1)
	// 预先达成两条：31007（完成类，stats 累加 2 次）与 31028。
	a.State.AchieveStats = map[int32]int32{2007: 2, 2023: 1}
	a.State.AchieveDone = map[int32]int64{31007: 1700000000, 31028: 1700000100}
	p4DrainFrames(t, f.cfg, a) // 清掉进本帧

	f.flow.SendShajieAchievements(1, "")

	frames := p4DrainFrames(t, f.cfg, a)
	fid517 := f.cfg.ByName(fnClientAchieveGet).ID
	fid522 := f.cfg.ByName(fnClientUpdateStats).ID
	got, ok := frames[fid517]
	if !ok || len(got) != 1 {
		t.Fatalf("517 帧数=%d want 1: %v", len(got), frames)
	}
	vals := got[0]
	if len(vals) != 3 {
		t.Fatalf("517 wire 值数=%d want 3（uid/point/arg）", len(vals))
	}
	if vals[0] != int32(1) {
		t.Fatalf("517 uid=%v want 1", vals[0])
	}
	if vals[1] != int32(20) {
		t.Fatalf("517 point=%v want 20（两条达成 × 10）", vals[1])
	}
	arg, ok := vals[2].(map[string]interface{})
	if !ok {
		t.Fatalf("517 arg 类型 %T want map", vals[2])
	}
	stats := arg["stats"].([]interface{})
	achieve := arg["achieve"].([]interface{})
	// 517 stats 条数跟数据同源：cat/type 命中「杀劫」的成就各占一行，stats2 再占一行。
	// 不写死数字——每加一个副本（梦境朝歌、临潼关）都会让总数变化，硬编码只会变成假回归。
	wantStats := 0
	for _, cp := range f.flow.Achievements.Copies {
		if cp == nil {
			continue
		}
		for _, ach := range cp.Achievements {
			if ach.Category != "杀劫" && ach.Type != "杀劫" {
				continue
			}
			wantStats++
			if ach.Stats2 > 0 {
				wantStats++
			}
		}
	}
	if len(stats) != wantStats {
		t.Fatalf("517 stats 条数=%d want %d（杀劫类成就 + stats2，含午门/东海/梦境朝歌/临潼关）", len(stats), wantStats)
	}
	if len(achieve) != 2 {
		t.Fatalf("517 achieve 条数=%d want 2（只回已达成的）", len(achieve))
	}
	found := map[int32]int32{}
	for _, raw := range stats {
		row := raw.(map[string]interface{})
		found[row["event"].(int32)] = row["value"].(int32)
	}
	if found[2007] != 2 || found[2023] != 1 || found[2008] != 0 {
		t.Fatalf("517 stats 值错误: %v", found)
	}
	for _, raw := range achieve {
		row := raw.(map[string]interface{})
		if row["event"] == int32(31007) && row["finishtime"] != int32(1700000000) {
			t.Fatalf("517 finishtime=%v want 1700000000", row["finishtime"])
		}
	}
	// 522：与 517 同源的 statslimit 行数。
	lim, ok := frames[fid522]
	if !ok || len(lim) != 1 {
		t.Fatalf("522 帧数=%d want 1: %v", len(lim), frames)
	}
	rows := lim[0][0].([]interface{})
	if len(rows) != wantStats {
		t.Fatalf("522 条数=%d want %d", len(rows), wantStats)
	}
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		if row["statslimit"] != int32(1) {
			t.Fatalf("522 statslimit=%v want 1", row["statslimit"])
		}
	}
}

// TestP4_C2S_523_525：523 拉全量回 517，525 拉进度回 520。
func TestP4_C2S_523_525(t *testing.T) {
	f := p4Fixture(t)
	dispatch := map[int]Handler{}
	RegisterShajieAchieveHandlers(dispatch, f.cfg, f.flow)
	fid523 := f.cfg.ByName(fnServerAchieveGet).ID
	fid525 := f.cfg.ByName(fnServerAchieveProgress).ID
	if dispatch[fid523] == nil || dispatch[fid525] == nil {
		t.Fatal("523/525 未注册")
	}
	a := f.w.ByUID(1)
	p4DrainFrames(t, f.cfg, a)

	// 523 wire 3 值：version(int32) / type(string) / id(int32)。
	args := decodeCall(t, f.cfg, fid523, []interface{}{int32(1), "杀劫", int32(1)})
	dispatch[fid523].Handle(a, args)
	frames := p4DrainFrames(t, f.cfg, a)
	if len(frames[f.cfg.ByName(fnClientAchieveGet).ID]) != 1 {
		t.Fatalf("523 应回一帧 517: %v", frames)
	}

	// 525 wire 0 值 → 520。
	args = decodeCall(t, f.cfg, fid525, nil)
	dispatch[fid525].Handle(a, args)
	frames = p4DrainFrames(t, f.cfg, a)
	got := frames[f.cfg.ByName(fnClientAchieveProgress).ID]
	if len(got) != 1 {
		t.Fatalf("525 应回一帧 520: %v", frames)
	}
	rows := got[0][0].([]interface{})
	if len(rows) != 2 {
		t.Fatalf("520 分类数=%d want 2（杀劫/伟绩）", len(rows))
	}
	foundKill := false
	for _, raw := range rows {
		row := raw.(map[string]interface{})
		if row["type"] == "杀劫" && row["finish_cnt"] == int32(0) {
			foundKill = true
		}
	}
	if !foundKill {
		t.Fatalf("520 行缺少「杀劫」且完成数 0: %v", rows)
	}
}

// TestP4_516OnGrant：达成时推 516（achievestats_t：achieve 单条 + stats 数组），
// 重复达成不重复推。
func TestP4_516OnGrant(t *testing.T) {
	f := p4Fixture(t)
	a := f.w.ByUID(1)
	p4DrainFrames(t, f.cfg, a)
	ach := p4AchByID(t, f, 31007)

	f.flow.grantAchievement(1, ach, 1)
	frames := p4DrainFrames(t, f.cfg, a)
	got := frames[f.cfg.ByName(fnClientAchieveFinish).ID]
	if len(got) != 1 {
		t.Fatalf("516 帧数=%d want 1", len(got))
	}
	vals := got[0]
	if len(vals) != 1 {
		t.Fatalf("516 wire 值数=%d want 1（achievestats_t）", len(vals))
	}
	data := vals[0].(map[string]interface{})
	ev := data["achieve"].(map[string]interface{})
	if ev["event"] != int32(31007) || ev["finishtime"] == int32(0) {
		t.Fatalf("516 achieve 行错误: %v", ev)
	}
	stats := data["stats"].([]interface{})
	if len(stats) != 1 {
		t.Fatalf("516 stats 条数=%d want 1", len(stats))
	}
	row := stats[0].(map[string]interface{})
	if row["event"] != int32(2007) || row["value"] != int32(1) {
		t.Fatalf("516 stats 行错误: %v", row)
	}

	// 重复达成：stats 累加（完成类按次数），但不再推 516。
	f.flow.grantAchievement(1, ach, 1)
	frames = p4DrainFrames(t, f.cfg, a)
	if len(frames[f.cfg.ByName(fnClientAchieveFinish).ID]) != 0 {
		t.Fatal("已达成过的成就不应重复推 516")
	}
	if v := a.State.AchieveStats[2007]; v != 2 {
		t.Fatalf("完成类 stats 应按次数累加，实得 %d want 2", v)
	}
}
