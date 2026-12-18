package fs2server

// wanshou_quest_internal_test.go —— 万兽鼎常规任务数据、一轮推进与战斗回归。
//
// 一轮 = 4 个魔念（贪/怨/痴/嗔）：每杀一个立即结算灵兽经验并导航下一个，
// 第 4 个杀完清空任务、轮完成 +1，回仙子可领下一轮。

import (
	"bytes"
	summonpkg "fs2server/internal/summon"
	"testing"
	"testing/fstest"
	"time"
)

func TestLoadWanshouQuest(t *testing.T) {
	d, err := LoadWanshouQuest()
	if err != nil {
		t.Fatalf("加载失败: %v", err)
	}
	if d.NPCID != 170 || d.LevelMin != 41 || d.KillNeed != 1 {
		t.Fatalf("基础字段错误: npc=%d level=%d need=%d", d.NPCID, d.LevelMin, d.KillNeed)
	}
	if len(d.Stages) != 4 {
		t.Fatalf("stages=%d，期望 4", len(d.Stages))
	}
	want := []string{"兽之贪念", "兽之怨念", "兽之痴念", "兽之嗔念"}
	for i, s := range d.Stages {
		if s.Monster != want[i] {
			t.Fatalf("stages[%d] monster=%q，期望 %q", i, s.Monster, want[i])
		}
		if s.ID == "" || s.Desc == "" {
			t.Fatalf("stages[%d] id/desc 为空", i)
		}
	}
}

func TestWanshouStageProgression(t *testing.T) {
	first, ok := WanshouFirstStage()
	if !ok || first.ID != "cg_wszdM001" {
		t.Fatalf("首阶段=%+v ok=%v", first, ok)
	}
	next, ok := WanshouStageAfter("cg_wszdM001")
	if !ok || next.ID != "cg_wszdM002" {
		t.Fatalf("M001 下一阶段=%+v ok=%v", next, ok)
	}
	if _, ok := WanshouStageAfter("cg_wszdM004"); ok {
		t.Fatal("M004 不应再有下一阶段")
	}
	if WanshouStageIndex("cg_wszdM002") != 1 {
		t.Fatalf("M002 序号=%d，期望 1", WanshouStageIndex("cg_wszdM002"))
	}
	if !WanshouIsLastStage("cg_wszdM004") || WanshouIsLastStage("cg_wszdM001") {
		t.Fatal("最后阶段判定错误")
	}
}

func TestWanshouRewardExpClamp(t *testing.T) {
	// 1 级灵兽升级门槛 2，除以 10 后为 0 → 保底 5000。
	low := NewSummonInstance(9001, 11011)
	if got := WanshouRewardExp(&low); got != 5000 {
		t.Fatalf("低级奖励=%d，期望 5000", got)
	}
	// 119 级门槛约 1.46 亿，除以 10 超过 50 万 → 封顶。
	high := NewSummonInstance(9002, 11011)
	high.Grade = 119
	if got := WanshouRewardExp(&high); got != 500000 {
		t.Fatalf("高级奖励=%d，期望 500000", got)
	}
	// 满级没有下一级门槛 → 保底 5000（调用方转存灵葫）。
	maxed := NewSummonInstance(9003, 11011)
	maxed.Grade = summonpkg.SummonGradeMax
	if got := WanshouRewardExp(&maxed); got != 5000 {
		t.Fatalf("满级奖励=%d，期望 5000", got)
	}
}

func TestNormalizeWanshou(t *testing.T) {
	st := &PlayerState{UID: 9001}
	st.WanshouQuestID = "cg_wszdM001"
	st.WanshouKills = 5
	NormalizeWanshou(st)
	if st.WanshouKills != 1 {
		t.Fatalf("越界击杀未钳制: %d", st.WanshouKills)
	}

	st.WanshouQuestID = "not_a_quest"
	st.WanshouKills = 3
	NormalizeWanshou(st)
	if st.WanshouQuestID != "" || st.WanshouKills != 0 {
		t.Fatalf("非法任务未清理: id=%q kills=%d", st.WanshouQuestID, st.WanshouKills)
	}

	st.WanshouQuestID = "cg_wszdM002"
	st.WanshouFinishCount = 3
	NormalizeWanshou(st)
	if st.WanshouQuestID != "cg_wszdM002" || st.WanshouFinishCount != 3 {
		t.Fatalf("合法任务被误改: id=%q count=%d", st.WanshouQuestID, st.WanshouFinishCount)
	}
}

func TestLoadWanshouQuestRejectsBadData(t *testing.T) {
	cases := map[string]string{
		"阶段数不足": `{"version":1,"npc_id":170,"level_min":41,"kill_need":1,"stages":[{"id":"a","monster":"兽之贪念","npc_id":172,"desc":"x"}]}`,
		"等级为0":  `{"version":1,"npc_id":170,"level_min":0,"kill_need":1,"stages":[]}`,
		"需求为0":  `{"version":1,"npc_id":170,"level_min":41,"kill_need":0,"stages":[]}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			fsys := fstest.MapFS{"embed/data/wanshou_quest.json": &fstest.MapFile{Data: []byte(body)}}
			if _, err := loadWanshouQuestFromFS(fsys); err == nil {
				t.Fatalf("非法配置未报错")
			}
		})
	}
}

func TestWanshouNPCMenuStates(t *testing.T) {
	d, err := LoadNPCData()
	if err != nil {
		t.Fatalf("npcs: %v", err)
	}
	n, ok := d.NPCByID(170)
	if !ok {
		t.Fatal("找不到灵兽仙子")
	}
	// 等级不足：只有说说话/算了，没有任务按钮。
	st := &PlayerState{Level: 40}
	m := NPCMenuForPlayer(st, 170, n)
	if len(m.Options) != 2 || m.Options[0].State != 0 {
		t.Fatalf("等级不足菜单错误: %+v", m.Options)
	}

	// 可领取：state=1，动作带第一轮首阶段（贪念）。
	st.Level = 41
	m = NPCMenuForPlayer(st, 170, n)
	if len(m.Options) != 3 || m.Options[0].State != 1 {
		t.Fatalf("可领取菜单错误: %+v", m.Options)
	}
	if m.Actions[0].Kind != "quest_accept" || m.Actions[0].Args[0] != "cg_wszdM001" {
		t.Fatalf("领取动作错误: %+v", m.Actions[0])
	}

	// 进行中：state=2「继续」，不再有提交按钮。
	st.WanshouQuestID = "cg_wszdM002"
	st.WanshouKills = 0
	m = NPCMenuForPlayer(st, 170, n)
	if m.Options[0].State != 2 || m.Actions[0].Args[0] != "cg_wszdM002" {
		t.Fatalf("继续菜单错误: %+v", m)
	}
}

func TestWanshouMonsterMenuStates(t *testing.T) {
	d, err := LoadNPCData()
	if err != nil {
		t.Fatalf("npcs: %v", err)
	}
	n, ok := d.NPCByID(172)
	if !ok {
		t.Fatal("找不到兽之贪念")
	}
	// 当前目标是它：出现挑战入口。
	st := &PlayerState{Level: 41, QuestState: QuestState{WanshouQuestID: "cg_wszdM001"}}
	m := NPCMenuForPlayer(st, 172, n)
	if len(m.Options) != 3 || m.Actions[0].Kind != "wanshou_fight" {
		t.Fatalf("目标魔念菜单错误: %+v", m)
	}
	// 目标换成下一阶段：不再给挑战入口。
	st.WanshouQuestID = "cg_wszdM002"
	m = NPCMenuForPlayer(st, 172, n)
	if len(m.Options) != 2 {
		t.Fatalf("非目标魔念菜单错误: %+v", m.Options)
	}
}

func addWanshouSummon(st *PlayerState, id uint32) *SummonInstance {
	s := NewSummonInstance(id, 11011)
	st.Summons = append(st.Summons, s)
	return &st.Summons[len(st.Summons)-1]
}

func collectWanshouFrames(ch <-chan []byte) (map[uint32]bool, []byte) {
	seen := map[uint32]bool{}
	var track []byte
	for i := 0; i < 80; i++ {
		select {
		case p := <-ch:
			seen[payloadPID(p)] = true
			if payloadPID(p) == 482 {
				track = p
			}
		default:
			time.Sleep(time.Millisecond)
		}
	}
	return seen, track
}

func TestWanshouRoundFlow(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := newQuestSession(t, srv)
	st := sess.actor.State
	st.Level = 41

	// 没有灵兽时领取被拒。
	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "" {
		t.Fatalf("无灵兽不应接取: %q", st.WanshouQuestID)
	}
	for len(ch) > 0 {
		<-ch
	}

	// 设置万兽鼎灵兽后领取第一轮。
	st.Summons = nil
	addWanshouSummon(st, 9101)
	st.TrainSummonID = 9101
	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "cg_wszdM001" {
		t.Fatalf("领取状态错误: %q", st.WanshouQuestID)
	}
	seen, track := collectWanshouFrames(ch)
	if !seen[467] || !seen[482] {
		t.Fatalf("领取应发 467/482，实得 %v", seen)
	}
	if track == nil || !bytes.Contains(track, []byte("LookNpc")) {
		t.Fatalf("482 追踪文本未带可点击寻路标记: %s", track)
	}

	// 前 3 个：每杀一个结算经验、470 完成、467/482 导航下一目标。
	for _, id := range []string{"cg_wszdM001", "cg_wszdM002", "cg_wszdM003"} {
		sum := findSummonByID(st, 9101)
		before := sum.Grade
		srv.Quest().advanceWanshouAfterKill(sess, st, id)
		next, hasNext := WanshouStageAfter(id)
		if !hasNext || st.WanshouQuestID != next.ID {
			t.Fatalf("%s 后任务=%q，期望 %q", id, st.WanshouQuestID, next.ID)
		}
		if sum.Grade <= before {
			t.Fatalf("%s 击杀后灵兽未获得经验", id)
		}
		seen, track = collectWanshouFrames(ch)
		if !seen[470] || !seen[467] || !seen[482] || track == nil {
			t.Fatalf("%s 击杀后帧错误: %v", id, seen)
		}
	}

	// 第 4 个：结算经验、470/469 清任务、轮完成 +1。
	sum := findSummonByID(st, 9101)
	before := sum.Grade
	srv.Quest().advanceWanshouAfterKill(sess, st, "cg_wszdM004")
	if st.WanshouQuestID != "" || st.WanshouFinishCount != 1 {
		t.Fatalf("一轮结束状态错误: id=%q count=%d", st.WanshouQuestID, st.WanshouFinishCount)
	}
	if sum.Grade <= before {
		t.Fatal("最后一杀灵兽未获得经验")
	}
	seen, _ = collectWanshouFrames(ch)
	if !seen[470] || !seen[469] {
		t.Fatalf("最后一杀应发 470/469，实得 %v", seen)
	}
}

func TestWanshouAcceptRejectsLowLevelAndConflict(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := newQuestSession(t, srv)
	st := sess.actor.State
	addWanshouSummon(st, 9001)
	st.TrainSummonID = 9001

	st.Level = 40
	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "" {
		t.Fatalf("等级不足不应接取: %q", st.WanshouQuestID)
	}

	st.Level = 41
	st.WanshouQuestID = "cg_wszdM002"
	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "cg_wszdM002" {
		t.Fatalf("已有任务不应被覆盖: %q", st.WanshouQuestID)
	}
}

func TestWanshouAcceptWithoutSummon(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := newQuestSession(t, srv)
	st := sess.actor.State
	st.Level = 41
	// 没设万兽鼎灵兽，也没设参战灵兽：拒绝领取，避免击杀时经验作废。
	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "" {
		t.Fatalf("无灵兽不应接取: %q", st.WanshouQuestID)
	}
}

func TestWanshouKillRewardsFightSummon(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, _ := newQuestSession(t, srv)
	st := sess.actor.State
	st.Level = 41
	// 只设参战灵兽，未设万兽鼎灵兽：奖励兜底给它。
	fight := NewSummonInstance(9201, 11011)
	st.Summons = []SummonInstance{fight}
	st.FightSummonID = 9201

	srv.Quest().HandleAcceptMission(sess, missionPayload("cg_wszdM001"))
	if st.WanshouQuestID != "cg_wszdM001" {
		t.Fatalf("领取失败: %q", st.WanshouQuestID)
	}
	sum := findSummonByID(st, 9201)
	before := sum.Grade
	srv.Quest().advanceWanshouAfterKill(sess, st, "cg_wszdM001")
	if sum.Grade <= before {
		t.Fatalf("参战灵兽未获得经验: %+v", sum)
	}
}

func TestWanshouNewRoundStartsAtFirst(t *testing.T) {
	d, err := LoadNPCData()
	if err != nil {
		t.Fatalf("npcs: %v", err)
	}
	n, ok := d.NPCByID(170)
	if !ok {
		t.Fatal("找不到灵兽仙子")
	}
	st := &PlayerState{Level: 41, QuestState: QuestState{WanshouFinishCount: 3}}
	m := NPCMenuForPlayer(st, 170, n)
	if m.Actions[0].Args[0] != "cg_wszdM001" {
		t.Fatalf("新一轮应从 M001 开始，实得 %v", m.Actions[0].Args[0])
	}
}

func TestWanshouFightKillCount(t *testing.T) {
	srv := newFinalServer()
	srv.World = NewWorld()
	sess, _, st := newFinalSession(t, srv, 300601)
	srv.World.Register(sess.actor)
	st.Level = 60
	addWanshouSummon(st, 9301)
	st.TrainSummonID = 9301
	st.WanshouQuestID = "cg_wszdM001"

	stage, ok := WanshouStageByID("cg_wszdM001")
	if !ok {
		t.Fatal("找不到 M001")
	}
	enemies := buildWanshouEnemies(stage, 1)
	if len(enemies) != 3 { // 本体 + 2×单人，与成汤之乱同规模
		t.Fatalf("单人敌方人数=%d，期望 3", len(enemies))
	}
	sum := findSummonByID(st, 9301)
	before := sum.Grade
	fs := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)},
		enemies, FightOpts{Mode: FightModeWanshou, WanshouStage: stage.ID})
	if fs == nil {
		t.Fatal("开战失败")
	}
	srv.Fight().FinishFight(fs, sess, true)
	if st.WanshouQuestID != "cg_wszdM002" {
		t.Fatalf("胜利后任务=%q，期望推进到 M002", st.WanshouQuestID)
	}
	if sum.Grade <= before {
		t.Fatal("战斗胜利后灵兽未获得经验")
	}
	fs.killTurnTimer()

	// 阶段不符：接 M002 打 M001，胜利不推进。
	st.WanshouQuestID = "cg_wszdM002"
	before = sum.Grade
	fs2 := srv.Fight().StartPartyFight(sess, []int32{int32(st.UID)},
		buildWanshouEnemies(stage, 1), FightOpts{Mode: FightModeWanshou, WanshouStage: stage.ID})
	if fs2 == nil {
		t.Fatal("第二场开战失败")
	}
	srv.Fight().FinishFight(fs2, sess, true)
	if st.WanshouQuestID != "cg_wszdM002" {
		t.Fatalf("阶段不符仍推进: %q", st.WanshouQuestID)
	}
	if sum.Grade != before {
		t.Fatal("阶段不符仍发经验")
	}
	fs2.killTurnTimer()
}

func TestWanshouMenuReturnOpensAcceptPanel(t *testing.T) {
	srv := NewServer(nil)
	srv.DisableNPCPush = true
	sess, ch := newQuestSession(t, srv)
	st := sess.actor.State
	st.Level = 41

	srv.NPC().HandleClickNPC(sess, 170) // 326：领取任务菜单
	seen := map[uint32]bool{}
	for i := 0; i < 60; i++ {
		select {
		case p := <-ch:
			seen[payloadPID(p)] = true
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if !seen[326] {
		t.Fatalf("点击仙子应发 326，实得 %v", seen)
	}

	// 点第一个选项（领取）→ 473 任务面板，正文必须带奖励文案。
	srv.NPC().HandleMenuReturn(sess, 170, 1)
	seen = map[uint32]bool{}
	var panel []byte
	for i := 0; i < 60; i++ {
		select {
		case p := <-ch:
			seen[payloadPID(p)] = true
			if payloadPID(p) == 473 {
				panel = p
			}
		default:
			time.Sleep(time.Millisecond)
		}
	}
	if !seen[473] {
		t.Fatalf("领取选项应发 473，实得 %v", seen)
	}
	if !bytes.Contains(panel, []byte("任务奖励：完成一轮可获得大量灵兽经验")) {
		t.Fatalf("473 正文未写奖励文案: %s", panel)
	}
}

func TestBuildShowQuestPanelContent(t *testing.T) {
	stage, ok := WanshouStageByID("cg_wszdM001")
	if !ok {
		t.Fatal("找不到 M001")
	}
	b := BuildShowQuestPanelContent(473, stage.ID, stage.Desc, "灵兽仙子", 31022, 170)
	if !bytes.Contains(b, []byte(stage.Desc)) {
		t.Fatalf("473 正文未包含阶段描述: %s", b)
	}
}
