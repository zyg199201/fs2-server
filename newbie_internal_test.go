package fs2server

// newbie_internal_test.go —— 序章任务链 P1（M001–M006）。

import "testing"

func TestNewbieDataLoad(t *testing.T) {
	tasks, texts, err := LoadNewbieData()
	if err != nil {
		t.Fatalf("解析序章数据失败: %v", err)
	}
	if len(tasks) != 17 {
		t.Fatalf("任务环数=%d want 17", len(tasks))
	}
	if len(texts) != 192 {
		t.Fatalf("对白条数=%d want 192", len(texts))
	}
	if tasks[1].Name != "轩辕使命" || tasks[1].Exp != 100 {
		t.Fatalf("M001 解析错: %+v", tasks[1])
	}
	if tasks[17].Exp != 800 {
		t.Fatalf("M017 经验错: %+v", tasks[17])
	}
}

func TestNewbiePrepareLoginAutoAyang(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 0
	st.NewbieStep = 0
	st.SceneID = 1002
	st.PosX, st.PosY = 483, 330
	srv := NewServer(nil)
	srv.newbiePrepareLogin(st)
	if st.NewbieStage != 1 || st.NewbieStep != 0 {
		t.Fatalf("1 级号应接 M001，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if st.SceneID != 1001 || st.PosX != 145 || st.PosY != 215 {
		t.Fatalf("应自动送到安阳柏鉴旁，实得 scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	// 已完成的号不再重置
	st.NewbieStage = 18
	st.SceneID = 1002
	srv.newbiePrepareLogin(st)
	if st.NewbieStage != 18 || st.SceneID != 1002 {
		t.Fatal("已完成序章的号不应被重置/传送")
	}
}

func TestNewbieTalkAdvance(t *testing.T) {
	st := newEscortTestState(1)
	st.NewbieStage = 1
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)
	if ok := sess.s.NewbieTalk(sess, "柏鉴之魂"); !ok {
		t.Fatal("M001 与柏鉴之魂对话应命中")
	}
	if st.NewbieStage != 2 {
		t.Fatalf("M001 完成后应进 M002，实得 stage=%d", st.NewbieStage)
	}
	if st.Exp != 100 {
		t.Fatalf("M001 完成应发 100 经验，实得 exp=%d level=%d", st.Exp, st.Level)
	}
	// 非目标 NPC 不命中
	if ok := sess.s.NewbieTalk(sess, "村长"); ok {
		t.Fatal("M002 目标不是村长，不应命中")
	}
}

func TestNewbieSnakeCount(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 6
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)
	for i := int32(0); i < NewbieSnakeCount; i++ {
		// 逐条打死：slot=i+1（与 spawn_npcs 的蛇编号一致），胜利记入击杀位图。
		sess.s.NewbieOnFightEnd(st, sess, true, i+1)
	}
	if st.NewbieStage != 7 {
		t.Fatalf("抓满 %d 条应完成 M006，实得 stage=%d count=%d", NewbieSnakeCount, st.NewbieStage, st.NewbieCount)
	}
	if st.NewbieCount != 0 {
		t.Fatalf("跨环后计数应清零，实得 %d", st.NewbieCount)
	}
	if st.NewbieKillMask != 0 {
		// 2026-12-11 改版：跨环即清击杀位图（M017 复用 slot 编号，残留会误滤）。
		t.Fatalf("跨环后击杀位图应清零，实得 %d", st.NewbieKillMask)
	}
}

func TestNewbieDoesNotTouchQuestID(t *testing.T) {
	st := newEscortTestState(1)
	st.QuestID = zhanmoTask
	st.NewbieStage = 1
	sess, _ := newEscortSession(t, st)
	sess.s.NewbieTalk(sess, "柏鉴之魂")
	if st.QuestID != zhanmoTask {
		t.Fatalf("序章推进不应覆盖 QuestID，实得 %q", st.QuestID)
	}
}

func TestBuildNPCTalkPages(t *testing.T) {
	p := BuildNPCTalkPages([]NPCTalkPage{
		{Icon: 32028, Name: "柏鉴之魂", Msg: "一"},
		{Icon: 32028, Name: "柏鉴之魂", Msg: "二"},
		{Icon: 32028, Name: "柏鉴之魂", Msg: "三"},
	})
	if payloadPID(p) != 327 {
		t.Fatalf("pid=%d", payloadPID(p))
	}
	// pages 字段是第 3 个 int32（pid/talkid 之后）
	pages := int(uint32(p[8]) | uint32(p[9])<<8 | uint32(p[10])<<16 | uint32(p[11])<<24)
	if pages != 3 {
		t.Fatalf("pages=%d want 3", pages)
	}
}

func TestNewbieConfigLoad(t *testing.T) {
	if err := LoadNewbieConfig(); err != nil {
		t.Fatalf("加载 newbie_quest.json 失败: %v", err)
	}
	cfg := NewbieStageCfgByNo(1)
	if cfg == nil || len(cfg.Steps) != 1 {
		t.Fatalf("M001 配置缺失: %+v", cfg)
	}
	// M001 对白=jq2..jq7：jq1 是开发占位吐槽（"小耗子…花姐ps"），2026-12-10 用户
	// 实测对话内容错误后从对白序列剔除，正式对白从 jq2"天地异象"起。
	if len(cfg.Steps[0].Dialog) != 6 || cfg.Steps[0].NPC != "柏鉴之魂" ||
		cfg.Steps[0].Dialog[0] != 2 {
		t.Fatalf("M001 步骤错: %+v", cfg.Steps[0])
	}
	if NewbieSnakeCount != 3 {
		t.Fatalf("蛇数量=%d want 3（2026-12-10 改版：村西刷 3 条蛇逐条打死）", NewbieSnakeCount)
	}
	for no := int32(1); no <= 17; no++ {
		if cfg := NewbieStageCfgByNo(no); cfg == nil || len(cfg.Steps) == 0 {
			t.Fatalf("第 %d 环配置缺失", no)
		}
	}
	if cfg := NewbieStageCfgByNo(17); cfg.Steps[0].Count != 1 {
		t.Fatalf("M017 应抓 1 条小蛇: %+v", cfg.Steps[0])
	}
	list := newbieSpawnForStep(1, 0)
	if len(list) != 1 || list[0].Name != "柏鉴之魂" {
		t.Fatalf("M001 动态 NPC 错: %+v", list)
	}
	snakes := newbieSpawnForStep(6, 0)
	if int32(len(snakes)) != NewbieSnakeCount {
		t.Fatalf("抓蛇环生成 %d 条，want %d", len(snakes), NewbieSnakeCount)
	}
}

func TestNewbieQuizM013(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 13
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)

	// 与宋异人对话：播 151-162 后进入第 1 题。
	if ok := sess.s.NewbieTalk(sess, "宋异人"); !ok {
		t.Fatal("M013 宋异人对话应命中")
	}
	if st.NewbieCount != 1 || st.NewbieStage != 13 {
		t.Fatalf("应进入第 1 题，实得 stage=%d count=%d", st.NewbieStage, st.NewbieCount)
	}

	// 答错不推进（第 1 题正确答案是 2，选 1 是错的）。
	sess.s.NewbieQuizAnswer(sess, 1)
	if st.NewbieCount != 1 || st.NewbieStage != 13 || st.NewbieQuizWrong != 1 {
		t.Fatalf("答错不应推进，实得 stage=%d count=%d wrong=%d", st.NewbieStage, st.NewbieCount, st.NewbieQuizWrong)
	}

	// 连答对 10 题 → 完成 M013。
	for i := 0; i < len(newbieQuizBank); i++ {
		sess.s.NewbieQuizAnswer(sess, newbieQuizBank[i].Answer)
	}
	if st.NewbieStage != 14 {
		t.Fatalf("答满 10 题应进 M014，实得 stage=%d count=%d", st.NewbieStage, st.NewbieCount)
	}
}

func TestNewbieFightLoseAdvanceM012(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 12
	st.NewbieStep = 1 // 御官战
	sess, _ := newEscortSession(t, st)
	sess.s.NewbieOnFightEnd(st, sess, false, 0)
	// M012 还有第 3 步（去宋异人家），失败后应推进到 step=2，环号仍是 12。
	if st.NewbieStage != 12 || st.NewbieStep != 2 {
		t.Fatalf("御官战失败应推进到宋异人步骤，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
}
