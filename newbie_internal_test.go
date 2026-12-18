package fs2server

// newbie_internal_test.go —— 序章任务链 P1（M001–M006）。

import (
	questcfg "fs2server/internal/quest"
	"testing"
)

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
	srv.newbie().newbiePrepareLogin(st)
	if st.NewbieStage != 1 || st.NewbieStep != 0 {
		t.Fatalf("1 级号应接 M001，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
	if st.SceneID != 1001 || st.PosX != 145 || st.PosY != 215 {
		t.Fatalf("应自动送到安阳柏鉴旁，实得 scene=%d pos=(%d,%d)", st.SceneID, st.PosX, st.PosY)
	}
	// 已完成的号不再重置
	st.NewbieStage = 18
	st.SceneID = 1002
	srv.newbie().newbiePrepareLogin(st)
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
	if ok := sess.s.newbie().NewbieTalk(sess, "柏鉴之魂"); !ok {
		t.Fatal("M001 与柏鉴之魂对话应命中")
	}
	if st.NewbieStage != 2 {
		t.Fatalf("M001 完成后应进 M002，实得 stage=%d", st.NewbieStage)
	}
	if st.Exp != 100 {
		t.Fatalf("M001 完成应发 100 经验，实得 exp=%d level=%d", st.Exp, st.Level)
	}
	// 非目标 NPC 不命中
	if ok := sess.s.newbie().NewbieTalk(sess, "村长"); ok {
		t.Fatal("M002 目标不是村长，不应命中")
	}
}

func TestNewbieSnakeCount(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 6
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)
	for i := int32(0); i < questcfg.NewbieSnakeCount; i++ {
		// 逐条打死：slot=i+1（与 spawn_npcs 的蛇编号一致），胜利记入击杀位图。
		sess.s.newbie().NewbieOnFightEnd(st, sess, true, i+1)
	}
	if st.NewbieStage != 7 {
		t.Fatalf("抓满 %d 条应完成 M006，实得 stage=%d count=%d", questcfg.NewbieSnakeCount, st.NewbieStage, st.NewbieCount)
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
	sess.s.newbie().NewbieTalk(sess, "柏鉴之魂")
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
	if err := questcfg.LoadNewbieConfig(); err != nil {
		t.Fatalf("加载 newbie_quest.json 失败: %v", err)
	}
	cfg := questcfg.NewbieStageCfgByNo(1)
	if cfg == nil || len(cfg.Steps) != 1 {
		t.Fatalf("M001 配置缺失: %+v", cfg)
	}
	// M001 对白=jq2..jq7：jq1 是开发占位吐槽（"小耗子…花姐ps"），2026-12-10 用户
	// 实测对话内容错误后从对白序列剔除，正式对白从 jq2"天地异象"起。
	if len(cfg.Steps[0].Dialog) != 6 || cfg.Steps[0].NPC != "柏鉴之魂" ||
		cfg.Steps[0].Dialog[0] != 2 {
		t.Fatalf("M001 步骤错: %+v", cfg.Steps[0])
	}
	if questcfg.NewbieSnakeCount != 3 {
		t.Fatalf("蛇数量=%d want 3（2026-12-10 改版：村西刷 3 条蛇逐条打死）", questcfg.NewbieSnakeCount)
	}
	for no := int32(1); no <= 17; no++ {
		if cfg := questcfg.NewbieStageCfgByNo(no); cfg == nil || len(cfg.Steps) == 0 {
			t.Fatalf("第 %d 环配置缺失", no)
		}
	}
	if cfg := questcfg.NewbieStageCfgByNo(17); cfg.Steps[0].Count != 1 {
		t.Fatalf("M017 应抓 1 条小蛇: %+v", cfg.Steps[0])
	}
	list := questcfg.NewbieSpawnForStep(1, 0)
	if len(list) != 1 || list[0].Name != "柏鉴之魂" {
		t.Fatalf("M001 动态 NPC 错: %+v", list)
	}
	snakes := questcfg.NewbieSpawnForStep(6, 0)
	if int32(len(snakes)) != questcfg.NewbieSnakeCount {
		t.Fatalf("抓蛇环生成 %d 条，want %d", len(snakes), questcfg.NewbieSnakeCount)
	}
	// 2026-12-11「重新捋一遍」修正：M002 追踪对齐轩辕实体、M017 补追踪坐标、
	// M015 哪吒/姜子牙避开驿丞 (91,102) 重叠。
	if s := questcfg.NewbieStageCfgByNo(2).Steps[0]; s.X != 147 || s.Y != 211 {
		t.Fatalf("M002 轩辕追踪坐标应 (147,211)，实得 (%d,%d)", s.X, s.Y)
	}
	if s := questcfg.NewbieStageCfgByNo(17).Steps[0]; s.Scene != 1002 || s.X != 466 || s.Y != 336 || s.FightExp != 300 {
		t.Fatalf("M017 小蛇配置错: %+v", s)
	}
	if s := questcfg.NewbieStageCfgByNo(15).Steps[1]; s.X != 92 || s.Y != 98 {
		t.Fatalf("M015 哪吒坐标应 (92,98)，实得 (%d,%d)", s.X, s.Y)
	}
	if n := questcfg.NewbieSpawnForStep(15, 1); len(n) != 1 || n[0].Name != "哪吒" || n[0].X != 92 || n[0].Y != 98 {
		t.Fatalf("M015 哪吒 spawn 错: %+v", n)
	}
	// 战斗经验配置：抓蛇 300/条、暗雷 2000/场、石官 3000、御官 590。
	for _, c := range []struct {
		no, step int32
		want     uint32
	}{
		{6, 0, 300}, {10, 1, 2000}, {11, 3, 3000}, {12, 1, 590}, {17, 0, 300},
	} {
		cfg := questcfg.NewbieStageCfgByNo(c.no)
		if cfg == nil || int(c.step) >= len(cfg.Steps) {
			t.Fatalf("M%03d 缺步骤 %d", c.no, c.step)
		}
		if got := cfg.Steps[c.step].FightExp; got != c.want {
			t.Fatalf("M%03d step%d FightExp=%d want %d", c.no, c.step, got, c.want)
		}
	}
}

func TestNewbieQuizM013(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 13
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)

	// 与宋异人对话：播 151-162 后进入第 1 题。
	if ok := sess.s.newbie().NewbieTalk(sess, "宋异人"); !ok {
		t.Fatal("M013 宋异人对话应命中")
	}
	if st.NewbieCount != 1 || st.NewbieStage != 13 {
		t.Fatalf("应进入第 1 题，实得 stage=%d count=%d", st.NewbieStage, st.NewbieCount)
	}

	// 答错不推进（第 1 题正确答案是 2，选 1 是错的）。
	sess.s.newbie().NewbieQuizAnswer(sess, 1)
	if st.NewbieCount != 1 || st.NewbieStage != 13 || st.NewbieQuizWrong != 1 {
		t.Fatalf("答错不应推进，实得 stage=%d count=%d wrong=%d", st.NewbieStage, st.NewbieCount, st.NewbieQuizWrong)
	}

	// 连答对 10 题 → 完成 M013。
	for i := 0; i < len(newbieQuizBank); i++ {
		sess.s.newbie().NewbieQuizAnswer(sess, newbieQuizBank[i].Answer)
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
	sess.s.newbie().NewbieOnFightEnd(st, sess, false, 0)
	// M012 还有第 3 步（去宋异人家），失败后应推进到 step=2，环号仍是 12。
	if st.NewbieStage != 12 || st.NewbieStep != 2 {
		t.Fatalf("御官战失败应推进到宋异人步骤，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
}

// TestNewbieQuizMenuDispatchM013 331 菜单返回 → newbie_quiz 动作分发到答题。
// 2026-12-11 真机：此前 npcs.go 的动作 switch 缺 newbie_quiz 分支，答题菜单
// 能弹出、点选项后 331 落到 switch 无匹配静默返回，M013「异人教诲」永远答不完。
// TestNewbiePrologueReachesLevel10 序章全部走完必须到 10 级（真机验收口径）：
// M005 前强制 6 级，6→10 需 23400；任务经验（M005–M017）19400 + 战斗经验
// 8790 = 28190，余量约 4790。少给战斗经验会在序章结束时卡在 9 级、接不了师门。
func TestNewbiePrologueReachesLevel10(t *testing.T) {
	if err := questcfg.LoadNewbieConfig(); err != nil {
		t.Fatalf("加载 newbie_quest.json 失败: %v", err)
	}
	taskExp := uint32(0)
	for no := int32(5); no <= 17; no++ {
		if task := NewbieTaskByNo(no); task != nil {
			taskExp += task.Exp
		}
	}
	fightExp := uint32(0)
	for no := int32(5); no <= 17; no++ {
		cfg := questcfg.NewbieStageCfgByNo(no)
		if cfg == nil {
			continue
		}
		for i := range cfg.Steps {
			fs := &cfg.Steps[i]
			if fs.FightExp == 0 {
				continue
			}
			rounds := uint32(1)
			if fs.Kind == "count" {
				kill := fs.FightKillCount
				if kill <= 0 {
					kill = 1
				}
				rounds = uint32(fs.Count / kill)
			}
			fightExp += fs.FightExp * rounds
		}
	}
	need := uint32(0)
	for lv := uint32(6); lv < 10; lv++ {
		need += ExpNextForLevel(lv)
	}
	if taskExp+fightExp < need {
		t.Fatalf("序章经验不足：任务 %d + 战斗 %d = %d < 6→10 需求 %d",
			taskExp, fightExp, taskExp+fightExp, need)
	}
}

// TestNewbieCombatExpGranted 战斗胜利发 fight_exp：M010 暗雷每场 2000。
func TestNewbieCombatExpGranted(t *testing.T) {
	st := newbieAmbushTestState() // 6 级、M010 第 2 步（暗雷）
	sess, _ := newEscortSession(t, st)
	sess.s.newbie().NewbieOnFightEnd(st, sess, true, 0)
	if st.Exp != 2000 {
		t.Fatalf("暗雷一场应 +2000 经验，实得 Exp=%d Level=%d", st.Exp, st.Level)
	}
	if st.NewbieCount != 5 {
		t.Fatalf("暗雷一场应 +5 采集，实得 %d", st.NewbieCount)
	}
}

// TestNewbieM014CarTeleportIntercept M014 车夫：点「去XX」传送选项也应先走剧情
// 推进（否则玩家被直接传送到轩辕坟、任务仍指回安阳车夫，卡任务）。
func TestNewbieM014CarTeleportIntercept(t *testing.T) {
	st := newEscortTestState(6)
	st.NewbieStage = 14
	st.NewbieStep = 1
	st.SceneID = 1001
	sess, _ := newEscortSession(t, st)
	// 车夫 id=55 的第 1 个菜单项是传送（去某城镇）。
	sess.s.NPC().HandleMenuReturn(sess, 55, 1)
	if st.NewbieStage != 15 || st.NewbieStep != 0 {
		t.Fatalf("M014 车夫传送选项应先推进到 M015，实得 stage=%d step=%d", st.NewbieStage, st.NewbieStep)
	}
}

// TestNewbieQuizMenuDispatchM013 331 菜单返回 → newbie_quiz 动作分发到答题。
// 2026-12-11 真机：此前 npcs.go 的动作 switch 缺 newbie_quiz 分支，答题菜单
// 能弹出、点选项后 331 落到 switch 无匹配静默返回，M013「异人教诲」永远答不完。
func TestNewbieQuizMenuDispatchM013(t *testing.T) {
	st := newEscortTestState(3)
	st.NewbieStage = 13
	st.NewbieStep = 0
	st.NewbieCount = 0
	sess, _ := newEscortSession(t, st)

	// 点宋异人：播对白后进入第 1 题（菜单 id = newbieQuizNPCID）。
	if ok := sess.s.newbie().NewbieTalk(sess, "宋异人"); !ok {
		t.Fatal("M013 宋异人对话应命中")
	}
	if st.NewbieCount != 1 {
		t.Fatalf("应进入第 1 题，实得 count=%d", st.NewbieCount)
	}

	// 模拟客户端逐题点选正确答案：331 菜单返回（npcID + 选项 1-based 下标）。
	for i := 0; i < len(newbieQuizBank); i++ {
		idx := int(st.NewbieCount)
		if idx < 1 || idx > len(newbieQuizBank) {
			t.Fatalf("第 %d 轮题目下标越界: count=%d", i+1, st.NewbieCount)
		}
		sess.s.NPC().HandleMenuReturn(sess, newbieQuizNPCID, newbieQuizBank[idx-1].Answer)
	}
	if st.NewbieStage != 14 {
		t.Fatalf("答满 10 题应进 M014，实得 stage=%d count=%d", st.NewbieStage, st.NewbieCount)
	}
}
