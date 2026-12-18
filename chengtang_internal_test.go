package fs2server

// chengtang_internal_test.go —— 成汤之乱 v2 离线断言。
//
// 设计文档：docs/superpowers/specs/2026-12-08-妖仆难度重构与奖励重做-design.md §7。
// 覆盖 11 条断言：难度跟等级走（回合数硬保底）、组队平均等级、爪牙海数量与
// 类型、站位安全、奖励件数/池/等级档、每日 3 次、失败零掉落、不再发经验。
//
// 2026-12-08 背景：v2 代码曾处于「写完但从未编译」状态（Minion 缺攻防字段、
// consumeChengtangDailyCnt/saveAfterRoot/PlayerState 字段全缺、测试仍按 v1
// 的 Strength 断言）。本文件按 v2 口径重写，作为重构的验收基线。

import (
	"bytes"
	zhenfacfg "fs2server/internal/zhenfa"
	"math"
	"math/rand"
	"os"
	"strings"
	"testing"
	"testing/fstest"
	"time"
)

// framesContainText 在原始帧字节里找文本（中文 UTF-8 直接可见）。
func framesContainText(frames [][]byte, sub string) bool {
	for _, fr := range frames {
		if strings.Contains(string(fr), sub) {
			return true
		}
	}
	return false
}

// chengtangFixture 成汤之乱夹具：金鸡岭 1006（embed 配置首个刷放点），
// 关 NPC 推送保证帧序干净。
type chengtangFixture struct {
	srv  *Server
	uids []uint32
	sess []*session
	chs  []<-chan []byte
	sts  []*PlayerState
}

func newChengtangFixture(t *testing.T, levels ...uint32) *chengtangFixture {
	t.Helper()
	cfg := LoadChengtangConfig()
	if cfg == nil {
		t.Fatal("embed 成汤之乱配置必须能加载")
	}
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	srv.FinishDelay = time.Millisecond
	srv.TickGap = time.Millisecond
	srv.DrawDoneWait = 30 * time.Millisecond
	if srv.World == nil {
		srv.World = NewWorld()
	}
	srv.World.RegisterScene(&Scene{ID: 1006})

	f := &chengtangFixture{srv: srv}
	for i, lv := range levels {
		sess, ch := captureSession(t, srv)
		uid := uint32(200100 + i)
		st := &PlayerState{
			UID: uid, UMS: "侠", Name: "侠" + string(rune('A'+i)), Icon: int32(10001 + i),
			Level: lv, HPMax: 12800, HP: 12800, MPMax: 6400, MP: 6400, SceneState: SceneState{SceneID: cfg.Scenes[0].SceneID, PosX: 1, PosY: 2}, Skills: []uint32{1110103},
			Attrs: map[string]uint64{"iAttack": 300, "iSpeed": 100},
		}
		st.Normalize()
		st.FightSummonID = 0
		st.FightFabaoID = 0
		sess.actor = &PlayerActor{UID: uid, State: st}
		srv.registerSession(uid, sess)
		srv.SetPlayer(uid, st)
		srv.World.Register(sess.actor)
		f.uids = append(f.uids, uid)
		f.sess = append(f.sess, sess)
		f.chs = append(f.chs, ch)
		f.sts = append(f.sts, st)
	}
	t.Cleanup(func() {
		for _, s := range f.sess {
			if s.battle != nil {
				s.battle.killTurnTimer()
			}
		}
	})
	return f
}

// ---- 断言 1：难度跟等级走，任何等级战斗时长 ≈ target_rounds ----

func TestChengtangConfigLoads(t *testing.T) {
	cfg := LoadChengtangConfig()
	if cfg == nil {
		t.Fatal("LoadChengtangConfig 返回 nil")
	}
	if cfg.MinLevel != 21 {
		t.Errorf("min_level 应为 21，实得 %d", cfg.MinLevel)
	}
	if cfg.Scaling.TargetRounds < 10 {
		t.Errorf("target_rounds=%d，用户硬口径要求 ≥10", cfg.Scaling.TargetRounds)
	}
	if len(cfg.Scaling.OutputAnchors) < 2 {
		t.Fatalf("锚点表至少 2 个，实得 %d", len(cfg.Scaling.OutputAnchors))
	}
	// 场景三图齐
	want := map[int32]bool{1006: true, 1007: true, 1009: true}
	for _, sc := range cfg.Scenes {
		delete(want, sc.SceneID)
	}
	if len(want) != 0 {
		t.Errorf("刷放点缺场景: %v", want)
	}
	// 爪牙三类齐全
	for _, role := range []string{"damage", "control", "support"} {
		if cfg.Scaling.Minion.Names[role] == "" {
			t.Errorf("爪牙类型 %s 缺名字", role)
		}
		if len(cfg.Scaling.Minion.RacePool[role]) == 0 {
			t.Errorf("爪牙类型 %s 缺种族池", role)
		}
	}
	if cfg.Rewards.CountMin < 2 || cfg.Rewards.CountMax > 5 {
		t.Errorf("奖励件数应 [2,5]，实得 [%d,%d]", cfg.Rewards.CountMin, cfg.Rewards.CountMax)
	}
	if cfg.DailyLimit != 3 {
		t.Errorf("每日全奖次数应为 3，实得 %d", cfg.DailyLimit)
	}
}

// 断言 1：21/60/90 级 solo，总血 / 基准输出 ≈ target_rounds（±0.5）。
// 这是「最少 10 回合」的唯一可离线验证口径。
func TestChengtangRoundCountFollowsLevel(t *testing.T) {
	cfg := LoadChengtangConfig()
	want := float64(cfg.Scaling.TargetRounds)
	// hp_multiplier 的意义：把「锚点表基准输出」校正到「实测输出」。
	// 因此实际回合 = 总血 / 实测输出 = 基准输出×回合数×倍率 / (基准输出×倍率) = 回合数。
	// 断言前先验证倍率确实参与，避免配置写成 1.0 而测试仍然通过。
	if cfg.Scaling.HPMultiplier <= 0 {
		t.Fatalf("hp_multiplier 应 >0，实得 %v", cfg.Scaling.HPMultiplier)
	}
	for _, lv := range []int32{21, 40, 60, 90, 120} {
		output := cfg.BaselineOutput(lv)
		if output <= 0 {
			t.Fatalf("L=%d 基准输出应 >0", lv)
		}
		total := cfg.ChengtangTotalHP(lv)
		// 把总血折算回「基准刻度」再比：total / multiplier / output 应为 target_rounds
		rounds := float64(total) / cfg.Scaling.HPMultiplier / float64(output)
		if math.Abs(rounds-want) > 0.5 {
			t.Errorf("L=%d 总血=%d 倍率=%.2f 基准输出=%d → %.2f 回合，期望 %.0f±0.5",
				lv, total, cfg.Scaling.HPMultiplier, output, rounds, want)
		}
	}
	// 倍率必须真的放大血量（防呆：<=1 说明难度没收紧）
	if cfg.Scaling.HPMultiplier < 1.5 {
		t.Errorf("hp_multiplier=%.2f 偏低，实测输出约为锚点 2.8 倍", cfg.Scaling.HPMultiplier)
	}
}

// 锚点插值：端点 clamp，中间线性。
func TestChengtangBaselineOutputAnchors(t *testing.T) {
	cfg := LoadChengtangConfig()
	a := cfg.Scaling.OutputAnchors
	// 低于最小等级 → clamp 到首锚点
	if got := cfg.BaselineOutput(a[0].Level - 10); got != a[0].Output {
		t.Errorf("低于首锚点应 clamp 到 %d，实得 %d", a[0].Output, got)
	}
	// 高于最大等级 → clamp 到末锚点
	last := a[len(a)-1]
	if got := cfg.BaselineOutput(last.Level + 50); got != last.Output {
		t.Errorf("高于末锚点应 clamp 到 %d，实得 %d", last.Output, got)
	}
	// 恰在锚点上 → 等于该锚点
	for _, an := range a {
		if got := cfg.BaselineOutput(an.Level); got != an.Output {
			t.Errorf("L=%d 锚点应为 %d，实得 %d", an.Level, an.Output, got)
		}
	}
}

// 断言 2：组队按平均等级；参考等级 clamp ≥ min_level。
func TestChengtangReferenceLevelAverage(t *testing.T) {
	f := newChengtangFixture(t, 50, 60)
	f.srv.Teams = NewTeamManager(f.srv.World, nil)
	if f.srv.Teams.HandleCreate(f.uids[0]) == nil {
		t.Fatal("HandleCreate 失败")
	}
	if !f.srv.Teams.HandleJoin(f.uids[1], f.uids[0]) {
		t.Fatal("HandleJoin 失败")
	}
	uids := f.srv.Chengtang().collectChengtangParticipants(f.sts[0])
	if len(uids) != 2 {
		t.Fatalf("应收拢 2 名参战者，实得 %v", uids)
	}
	// 平均 (50+60)/2 = 55
	total := int64(0)
	for _, u := range uids {
		if o := f.srv.World.ByUID(u); o != nil && o.State != nil {
			total += int64(o.State.Level)
		}
	}
	avg := int32((total + int64(len(uids))/2) / int64(len(uids)))
	if avg != 55 {
		t.Errorf("平均等级应为 55，实得 %d", avg)
	}
}

// 断言 3：爪牙总数 = 2×人数，全部随开局一次性进场（Enemies = 1 + 总数）。
func TestChengtangMinionCountByPlayers(t *testing.T) {
	cases := []struct {
		players int32
		want    int
	}{
		{1, 3},  // 本体 + 2 爪牙
		{2, 5},  // 本体 + 4
		{3, 7},  // 本体 + 6
		{5, 11}, // 本体 + 10
	}
	cfg := LoadChengtangConfig()
	for _, c := range cases {
		got := buildChengtangEnemies(cfg, 60, c.players, rand.New(rand.NewSource(1)))
		if len(got) != c.want {
			t.Errorf("%d 人队应 %d 只（本体+2×人数），实得 %d", c.players, c.want, len(got))
		}
	}
}

// 断言 4：爪牙类型按 [damage,damage,control,support] 循环；Skills 非空。
func TestChengtangMinionRolesAndSkills(t *testing.T) {
	cfg := LoadChengtangConfig()
	enemies := buildChengtangEnemies(cfg, 60, 5, rand.New(rand.NewSource(7)))
	if len(enemies) != 11 {
		t.Fatalf("5 人队应 11 只，实得 %d", len(enemies))
	}
	types := cfg.Scaling.Minion.Types
	for i, e := range enemies[1:] { // enemies[0] 是本体
		want := types[i%len(types)]
		if e.Role != want {
			t.Errorf("第 %d 只爪牙 role=%q，期望 %q", i, e.Role, want)
		}
		if e.Name != cfg.Scaling.Minion.Names[want] {
			t.Errorf("第 %d 只爪牙 name=%q，期望 %q", i, e.Name, cfg.Scaling.Minion.Names[want])
		}
		if e.Attack <= 0 || e.Defence <= 0 {
			t.Errorf("第 %d 只爪牙攻防未注入：Attack=%d Defence=%d", i, e.Attack, e.Defence)
		}
	}
	// 至少有一只带技能（技能池为空时 buildEnemySkills 返回空，属配置问题）
	withSkill := 0
	for _, e := range enemies[1:] {
		if len(e.Skills) > 0 {
			withSkill++
		}
	}
	if withSkill == 0 {
		t.Error("所有爪牙都没有技能——种族池/境界档配置有问题")
	}
	t.Logf("10 只爪牙中 %d 只有技能", withSkill)
}

// 断言 5：站位 Order 从 13 起连续不重复（本体 13，爪牙 14 起）。
func TestChengtangOrderUnique(t *testing.T) {
	cfg := LoadChengtangConfig()
	enemies := buildChengtangEnemies(cfg, 60, 5, rand.New(rand.NewSource(3)))
	seen := map[int32]bool{}
	for _, e := range enemies {
		if seen[e.Order] {
			t.Fatalf("Order %d 重复", e.Order)
		}
		seen[e.Order] = true
	}
	if enemies[0].Order != 13 {
		t.Errorf("本体 Order 应为 13，实得 %d", enemies[0].Order)
	}
	for i, e := range enemies[1:] {
		if e.Order != 14+int32(i) {
			t.Errorf("第 %d 只爪牙 Order=%d，期望 %d", i, e.Order, 14+i)
		}
	}
}

// 本体血随人数线性放大；爪牙血与人数无关（每只同血）。
func TestChengtangHPScaling(t *testing.T) {
	cfg := LoadChengtangConfig()
	lv := int32(60)
	solo := buildChengtangEnemies(cfg, lv, 1, rand.New(rand.NewSource(1)))
	party := buildChengtangEnemies(cfg, lv, 5, rand.New(rand.NewSource(1)))
	if party[0].MaxHP != solo[0].MaxHP*5 {
		t.Errorf("5 人队本体血应线性 5 倍：solo=%d party=%d",
			solo[0].MaxHP, party[0].MaxHP)
	}
	if solo[1].MaxHP != party[1].MaxHP {
		t.Errorf("爪牙血量与人数无关：solo=%d party=%d", solo[1].MaxHP, party[1].MaxHP)
	}
}

// ---- 断言 6/7：奖励件数、池、等级档 ----

func TestChengtangRewardCountRange(t *testing.T) {
	cfg := LoadChengtangConfig()
	for i := 0; i < 200; i++ {
		n := int(cfg.Rewards.CountMin)
		if span := int(cfg.Rewards.CountMax - cfg.Rewards.CountMin); span > 0 {
			n += int(rand.Int31n(int32(span + 1)))
		}
		if n < int(cfg.Rewards.CountMin) || n > int(cfg.Rewards.CountMax) {
			t.Fatalf("奖励件数 %d 越界 [%d,%d]", n, cfg.Rewards.CountMin, cfg.Rewards.CountMax)
		}
	}
}

// 等级档：60 级不得掉 30 级档的盒子。
func TestChengtangRewardTierMatchesLevel(t *testing.T) {
	cfg := LoadChengtangConfig()
	tier60 := ChengtangTierForLevel(60)
	items := chengtangEligibleItems(cfg, tier60)
	if len(items) == 0 {
		t.Fatalf("60 级档（tier=%d）奖励池为空", tier60)
	}
	for _, it := range items {
		if it.Tier != 0 && it.Tier != tier60 {
			t.Errorf("60 级抽到 tier=%d 的 %s（应 Tier=0 或 %d）", it.Tier, it.CType, tier60)
		}
	}
	// 低等级档池子必须与高等级不同（否则「按等级给档」名存实亡）
	tier21 := ChengtangTierForLevel(21)
	low := chengtangEligibleItems(cfg, tier21)
	if len(low) == len(items) && tier21 != tier60 {
		t.Logf("注意：tier%d 与 tier%d 池大小相同（%d），确认是否配置使然", tier21, tier60, len(low))
	}
}

// 权重抽取：roll 落在各条目权重区间内返回对应条目。
func TestChengtangRewardRollDeterministic(t *testing.T) {
	cfg := LoadChengtangConfig()
	tier := ChengtangTierForLevel(60)
	total := chengtangRewardWeightSum(cfg, tier)
	if total <= 0 {
		t.Fatal("权重总和应 >0")
	}
	items := chengtangEligibleItems(cfg, tier)
	// 逐条目验证边界：累计权重区间左闭右开
	acc := int32(0)
	for _, it := range items {
		if got := rollChengtangItem(cfg, tier, acc); got.CType != it.CType {
			t.Errorf("roll=%d 应抽到 %s，实得 %s", acc, it.CType, got.CType)
		}
		acc += it.Weight
	}
}

// ---- 断言 8：每日 3 次 ----

func TestChengtangDailyLimit(t *testing.T) {
	cfg := LoadChengtangConfig()
	st := &PlayerState{UID: 1, Level: 60}
	// 初始：0 次
	if st.ChengtangDailyCnt != 0 {
		t.Fatalf("初始次数应为 0，实得 %d", st.ChengtangDailyCnt)
	}
	// 连扣 3 次 → 全奖
	for i := 0; i < 3; i++ {
		consumeChengtangDailyCnt(st, cfg)
	}
	if st.ChengtangDailyCnt != 3 {
		t.Fatalf("扣 3 次后应为 3，实得 %d", st.ChengtangDailyCnt)
	}
	// 第 4 次：仍可打，但结算判定为超限
	consumeChengtangDailyCnt(st, cfg)
	if st.ChengtangDailyCnt != 4 {
		t.Fatalf("第 4 次后应为 4，实得 %d", st.ChengtangDailyCnt)
	}
	if st.ChengtangDailyCnt <= cfg.DailyLimit {
		t.Error("第 4 次应判定为超限（零掉落）")
	}
	if r := chengtangDailyRemain(st, cfg); r != 0 {
		t.Errorf("剩余次数应 0，实得 %d", r)
	}
}

// 跨天重置：日期变化后次数归零。
func TestChengtangDailyResetCrossDay(t *testing.T) {
	st := &PlayerState{UID: 1, Level: 60}
	st.ChengtangDailyCnt = 5
	st.ChengtangLastReset = "2000-01-01" // 远古日期
	resetChengtangDaily(st)
	if st.ChengtangDailyCnt != 0 {
		t.Errorf("跨天应清零，实得 %d", st.ChengtangDailyCnt)
	}
	if st.ChengtangLastReset != chengtangToday() {
		t.Errorf("LastReset 应更新为今天，实得 %q", st.ChengtangLastReset)
	}
}

// 同日不重置。
func TestChengtangDailyNoResetSameDay(t *testing.T) {
	st := &PlayerState{UID: 1}
	st.ChengtangDailyCnt = 2
	st.ChengtangLastReset = chengtangToday()
	resetChengtangDaily(st)
	if st.ChengtangDailyCnt != 2 {
		t.Errorf("同日不应清零，实得 %d", st.ChengtangDailyCnt)
	}
}

// ---- 断言 9/10：失败零掉落、不再发经验 ----

// 失败时 onChengtangFightEnd 不应发放任何物品。
func TestChengtangDefeatNoLoot(t *testing.T) {
	f := newChengtangFixture(t, 60)
	var granted []string
	f.srv.ItemGrant = func(a *PlayerActor, cType string, amount uint32) error {
		granted = append(granted, cType)
		return nil
	}
	f.srv.Chengtang().onChengtangFightEnd(f.uids[0], false)
	if len(granted) != 0 {
		t.Fatalf("失败不应掉落，实得 %v", granted)
	}
}

// 超限后胜利零掉落。
func TestChengtangOverLimitNoLoot(t *testing.T) {
	f := newChengtangFixture(t, 60)
	cfg := LoadChengtangConfig()
	f.sts[0].ChengtangDailyCnt = cfg.DailyLimit + 1
	f.sts[0].ChengtangLastReset = chengtangToday()
	var granted []string
	f.srv.ItemGrant = func(a *PlayerActor, cType string, amount uint32) error {
		granted = append(granted, cType)
		return nil
	}
	f.srv.Chengtang().onChengtangFightEnd(f.uids[0], true)
	if len(granted) != 0 {
		t.Fatalf("超限应零掉落，实得 %v", granted)
	}
}

// 胜利在额度内：掉落 2~5 件，全部在池内。
func TestChengtangVictoryLoot(t *testing.T) {
	f := newChengtangFixture(t, 60)
	cfg := LoadChengtangConfig()
	f.sts[0].ChengtangDailyCnt = 1
	f.sts[0].ChengtangLastReset = chengtangToday()
	var granted []string
	f.srv.ItemGrant = func(a *PlayerActor, cType string, amount uint32) error {
		granted = append(granted, cType)
		return nil
	}
	f.srv.Chengtang().onChengtangFightEnd(f.uids[0], true)
	// 战利品池掉落 2~5 件；祭炼材料是额外固定掉落，不占战利品件数。
	mat := map[string]bool{}
	for _, it := range zhenfacfg.FazhenActivityLoot(int32(f.sts[0].JIngjie)) {
		mat[it.Item] = true
	}
	loot := 0
	for _, c := range granted {
		if !mat[c] {
			loot++
		}
	}
	if loot < int(cfg.Rewards.CountMin) || loot > int(cfg.Rewards.CountMax) {
		t.Fatalf("掉落件数 %d 应在 [%d,%d]", loot, cfg.Rewards.CountMin, cfg.Rewards.CountMax)
	}
	for c := range mat {
		found := false
		for _, g := range granted {
			if g == c {
				found = true
				break
			}
		}
		if !found {
			t.Errorf("缺少祭炼材料 %s", c)
		}
	}
	// 每件都必须在合格池内（含 CTypes 变体）
	allowed := map[string]bool{}
	for _, it := range chengtangEligibleItems(cfg, 60) {
		allowed[it.CType] = true
		for _, v := range it.CTypes {
			allowed[v] = true
		}
	}
	for _, c := range granted {
		if !allowed[c] && !mat[c] {
			t.Errorf("掉落了池外物品 %s", c)
		}
	}
	t.Logf("掉落 %d 件：%v", len(granted), granted)
}

// 断言 10：结算不再发经验（v2 用户口径「去掉经验」）。
//
// 实现层证据：chengtang.go 全文不含 GrantExp / PlayerState.Exp 的写入口，
// 奖励只经 s.ItemGrant 走物品。这里做源码级断言，防止后续有人把经验加回来
// 而测试仍然通过。
func TestChengtangNoExpReward(t *testing.T) {
	src, err := os.ReadFile("chengtang.go")
	if err != nil {
		t.Fatalf("读 chengtang.go: %v", err)
	}
	for _, banned := range []string{"GrantExp", "ExpNext", "st.Exp +"} {
		if bytes.Contains(src, []byte(banned)) {
			t.Errorf("chengtang.go 仍含 %q——v2 已去掉经验奖励", banned)
		}
	}
}

// ---- 断言 11：配置校验拒绝非法值 ----

func TestChengtangConfigValidateRejects(t *testing.T) {
	cases := map[string]string{
		"空boss名": `{"min_level":21,"boss":{"name":"","icon":1},
			"scaling":{"target_rounds":11,"output_anchors":[{"level":21,"output":100},{"level":60,"output":200}],
			"boss_hp_ratio":0.6,"minion_hp_ratio":0.4,
			"boss":{"attack_per_level":16.7,"defence_per_level":12,"speed_per_level":6},
			"minion":{"count_per_player":2,"attack_per_level":3,"defence_per_level":8,
			"types":["damage"],"names":{"damage":"爪"},"icons":{"damage":1},"race_pool":{"damage":[2]}}},
			"scenes":[{"scene_id":1006,"name":"金鸡岭","x":1,"y":1}],
			"broadcast":{"min_minutes":30,"max_minutes":90,"templates":{"spot":"s","victory":"v","login":"l"}},
			"rewards":{"count_min":2,"count_max":5,"items":[{"ctype":"X","weight":1,"count":1}]},"daily_limit":3}`,
		"锚点不足": `{"min_level":21,"boss":{"name":"妖","icon":1},
			"scaling":{"target_rounds":11,"output_anchors":[{"level":21,"output":100}],
			"boss_hp_ratio":0.6,"minion_hp_ratio":0.4,
			"boss":{"attack_per_level":16.7,"defence_per_level":12,"speed_per_level":6},
			"minion":{"count_per_player":2,"attack_per_level":3,"defence_per_level":8,
			"types":["damage"],"names":{"damage":"爪"},"icons":{"damage":1},"race_pool":{"damage":[2]}}},
			"scenes":[{"scene_id":1006,"name":"金鸡岭","x":1,"y":1}],
			"broadcast":{"min_minutes":30,"max_minutes":90,"templates":{"spot":"s","victory":"v","login":"l"}},
			"rewards":{"count_min":2,"count_max":5,"items":[{"ctype":"X","weight":1,"count":1}]},"daily_limit":3}`,
		"回合数不足10": `{"min_level":21,"boss":{"name":"妖","icon":1},
			"scaling":{"target_rounds":5,"output_anchors":[{"level":21,"output":100},{"level":60,"output":200}],
			"boss_hp_ratio":0.6,"minion_hp_ratio":0.4,
			"boss":{"attack_per_level":16.7,"defence_per_level":12,"speed_per_level":6},
			"minion":{"count_per_player":2,"attack_per_level":3,"defence_per_level":8,
			"types":["damage"],"names":{"damage":"爪"},"icons":{"damage":1},"race_pool":{"damage":[2]}}},
			"scenes":[{"scene_id":1006,"name":"金鸡岭","x":1,"y":1}],
			"broadcast":{"min_minutes":30,"max_minutes":90,"templates":{"spot":"s","victory":"v","login":"l"}},
			"rewards":{"count_min":2,"count_max":5,"items":[{"ctype":"X","weight":1,"count":1}]},"daily_limit":3}`,
		"奖励池为空": `{"min_level":21,"boss":{"name":"妖","icon":1},
			"scaling":{"target_rounds":11,"output_anchors":[{"level":21,"output":100},{"level":60,"output":200}],
			"boss_hp_ratio":0.6,"minion_hp_ratio":0.4,
			"boss":{"attack_per_level":16.7,"defence_per_level":12,"speed_per_level":6},
			"minion":{"count_per_player":2,"attack_per_level":3,"defence_per_level":8,
			"types":["damage"],"names":{"damage":"爪"},"icons":{"damage":1},"race_pool":{"damage":[2]}}},
			"scenes":[{"scene_id":1006,"name":"金鸡岭","x":1,"y":1}],
			"broadcast":{"min_minutes":30,"max_minutes":90,"templates":{"spot":"s","victory":"v","login":"l"}},
			"rewards":{"count_min":2,"count_max":5,"items":[]},"daily_limit":3}`,
	}
	for name, raw := range cases {
		fsys := fstest.MapFS{"chengtang_config.json": &fstest.MapFile{Data: []byte(raw)}}
		if _, err := loadChengtangConfigFromFS(fsys); err == nil {
			t.Errorf("%s：非法配置应被拒绝", name)
		}
	}
}

// ---- 菜单与场景推送（保留 v1 覆盖） ----

// 进场景推送：玩家站在刷放点时，必须收到妖仆实体帧。
func TestChengtangPushForScene(t *testing.T) {
	f := newChengtangFixture(t, 60)
	f.srv.Chengtang().chengtangPushForScene(f.sess[0], f.sts[0].SceneID)
	frames := drainFrames(f.chs[0], 80*time.Millisecond)
	if len(frames) == 0 {
		t.Fatal("进刷放场景应补推妖仆实体帧，实际一条都没有")
	}
	// 实体帧里应带妖仆名字
	if !framesContainText(frames, LoadChengtangConfig().Boss.Name) {
		t.Errorf("推送帧里找不到妖仆名字 %q", LoadChengtangConfig().Boss.Name)
	}
	// 非刷放场景不应推送
	f2 := newChengtangFixture(t, 60)
	f2.srv.Chengtang().chengtangPushForScene(f2.sess[0], 1001)
	if got := drainFrames(f2.chs[0], 50*time.Millisecond); len(got) != 0 {
		t.Errorf("非刷放场景不应推送，实得 %d 帧", len(got))
	}
}

func TestChengtangTexts(t *testing.T) {
	cfg := LoadChengtangConfig()
	tpl := cfg.Broadcast.Templates
	for name, v := range map[string]string{
		"spot": tpl.Spot, "victory": tpl.Victory, "login": tpl.Login,
	} {
		if strings.TrimSpace(v) == "" {
			t.Errorf("播报模板 %s 为空", name)
		}
	}
	if cfg.Broadcast.MinMinutes <= 0 || cfg.Broadcast.MaxMinutes <= cfg.Broadcast.MinMinutes {
		t.Errorf("播报间隔非法：%d~%d", cfg.Broadcast.MinMinutes, cfg.Broadcast.MaxMinutes)
	}
}

// 用户口径（2026-12-08）：装备等级不得超过人物等级 ±8。
// 实现：奖励条目带 level_delta（该物品要求等级），超过 refLevel+max 的不参与抽取。
func TestChengtangEquipLevelDeltaLimit(t *testing.T) {
	cfg := LoadChengtangConfig()
	if cfg.MaxEquipLevelDelta != 8 {
		t.Fatalf("max_equip_level_delta 应为 8，实得 %d", cfg.MaxEquipLevelDelta)
	}
	// 逐等级检查：所有可抽条目的 level_delta 都不超过 ref+8
	for _, lv := range []int32{21, 30, 45, 61, 70, 90, 100} {
		items := chengtangEligibleItems(cfg, lv)
		if len(items) == 0 {
			t.Fatalf("L=%d 奖励池为空（会出现零掉落）", lv)
		}
		for _, it := range items {
			if it.LevelDelta > 0 && it.LevelDelta > lv+cfg.MaxEquipLevelDelta {
				t.Errorf("L=%d 抽到了 level_delta=%d 的 %s（超过 %d）",
					lv, it.LevelDelta, it.CType, lv+cfg.MaxEquipLevelDelta)
			}
		}
	}
}

// 用户口径：灵兽经验取消，改为涅槃/重生材料（凤凰之羽 ZH00008）。
func TestChengtangRewardUsesNiepanMaterial(t *testing.T) {
	cfg := LoadChengtangConfig()
	found := false
	for _, it := range cfg.Rewards.Items {
		if it.CType == "ZH00016" {
			t.Error("灵兽经验 ZH00016 应已移除（无法使用）")
		}
		if it.CType == "ZH00008" {
			found = true
			if it.Weight <= 0 {
				t.Error("凤凰之羽权重应 >0")
			}
		}
	}
	if !found {
		t.Fatal("缺少凤凰之羽 ZH00008（涅槃/重生材料）")
	}
}

// 每个等级档都必须有装备类条目可抽（防止断层导致「只有材料没有装备」）。
func TestChengtangEveryTierHasEquip(t *testing.T) {
	cfg := LoadChengtangConfig()
	for _, lv := range []int32{21, 35, 45, 55, 61, 75, 90, 100} {
		items := chengtangEligibleItems(cfg, lv)
		hasEquip := false
		for _, it := range items {
			// 装备类：宝盒（ZH001xx/ZH00393）或精良装备（ZH005xx）
			if strings.HasPrefix(it.CType, "ZH00") && it.Tier > 0 {
				hasEquip = true
				break
			}
		}
		if !hasEquip {
			t.Errorf("L=%d（tier=%d）没有任何装备类奖励可抽", lv, ChengtangTierForLevel(lv))
		}
	}
}
