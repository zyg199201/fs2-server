package fs2server

// activity_answer.go —— 每日答题（活动 42）降级版。
//
// 官方描述：每天回答纪灵提出的 5 个账号安全小问题，完成 5 次答题得 5 赏金。
// 客户端问答面板协议未定案，先做「NPC 菜单四选一」降级版：
//   点纪灵 → 「每日答题」→ 每题一个菜单（题面 + 四个选项），
//   每选一次记 ActivityProgress(42,1)，满 5 题自动结算 5 赏金。
//
// 题库在 embed/data/activity_answer_questions.json；每天用北京时间日期做随机
// 起点，当天 5 题稳定、隔天换题。问答只是降级交互，正确答案用于反馈，不计入
// 完成判定——完成判定只认「答了几题」（act_acount=5），与官方「5 次答题」一致。

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/assets"
	"hash/fnv"
	"log"
	"sync"
)

const (
	// ActivityDailyAnswer 每日答题（act_acount=5，liliang_point=5）。
	ActivityDailyAnswer int32 = 42

	answerNPCID    int32 = 202 // 纪灵
	answerNPCName        = "纪灵"
	answerLevelMin int32 = 14 // act_level=14
	answerPerDay   int32 = 5  // 每天 5 题（与 act_acount 一致）
)

// AnswerQuestion 一道四选一题。
type AnswerQuestion struct {
	Q       string   `json:"q"`
	Options []string `json:"options"`
	Answer  int      `json:"answer"` // 正确选项下标 0..len(Options)-1
}

var (
	answerQuestionsOnce sync.Once
	answerQuestions     []AnswerQuestion
	answerQuestionsErr  error
)

// LoadAnswerQuestions 载入题库（单例）。
func LoadAnswerQuestions() ([]AnswerQuestion, error) {
	answerQuestionsOnce.Do(func() {
		raw, err := assets.EmbedAll.ReadFile("embed/data/activity_answer_questions.json")
		if err != nil {
			answerQuestionsErr = fmt.Errorf("读 activity_answer_questions.json: %w", err)
			return
		}
		var doc struct {
			Questions []AnswerQuestion `json:"questions"`
		}
		if err := json.Unmarshal(raw, &doc); err != nil {
			answerQuestionsErr = fmt.Errorf("解析 activity_answer_questions.json: %w", err)
			return
		}
		answerQuestions = doc.Questions
		if len(answerQuestions) == 0 {
			answerQuestionsErr = fmt.Errorf("activity_answer_questions.json 题库为空")
			return
		}
		log.Printf("activity_answer: 载入题库 %d 题", len(answerQuestions))
	})
	return answerQuestions, answerQuestionsErr
}

// answerDaySeed 用北京时间日期做每日随机起点：当天稳定、隔天换题。
func answerDaySeed() uint32 {
	h := fnv.New32a()
	_, _ = h.Write([]byte(activityToday()))
	return h.Sum32()
}

// answerQuestionFor 返回「第 qNum 题」（0 起）当天对应题目；题库为空回 false。
func answerQuestionFor(qNum int32) (AnswerQuestion, bool) {
	qs, err := LoadAnswerQuestions()
	if err != nil || len(qs) == 0 {
		return AnswerQuestion{}, false
	}
	idx := (int(answerDaySeed()) + int(qNum)) % len(qs)
	if idx < 0 {
		idx += len(qs)
	}
	return qs[idx], true
}

// pushAnswerQuestion 下发一题的四选一菜单，并更新 session 快照供 331 回查。
func (svc *ActivityService) pushAnswerQuestion(sess *session, m NPCMenu, qNum int32) {
	q, ok := answerQuestionFor(qNum)
	if !ok {
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "题库暂未准备好，请稍后再试。"))
		return
	}
	options := make([]MenuOption, 0, len(q.Options))
	actions := make([]MenuAction, 0, len(q.Options))
	for i, opt := range q.Options {
		options = append(options, MenuOption{Type: "text", Text: opt, State: 0})
		actions = append(actions, MenuAction{Kind: "answer", Args: []interface{}{qNum, int32(i)}})
	}
	title := fmt.Sprintf("【每日答题 %d/%d】%s", qNum+1, answerPerDay, q.Q)
	menu := NPCMenu{
		NPCID:   m.NPCID,
		Name:    m.Name,
		Title:   title,
		Icon:    m.Icon,
		Options: options,
		Actions: actions,
	}
	sess.menuSnapshot = menu
	sess.menuSnapshotNPC = m.NPCID
	svc.sendPacket(sess, BuildMenu(m.NPCID, menu.Name, menu.Title, menu.Options, menu.Icon))
}

// handleAnswerStart 处理「每日答题」入口。
func (svc *ActivityService) handleAnswerStart(sess *session, m NPCMenu) {
	st := sess.actor.State
	if st.Level < uint32(answerLevelMin) {
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "达到 14 级后才能参与每日答题。"))
		return
	}
	if ActivityRemaining(st, ActivityDailyAnswer) <= 0 {
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "今日答题已全部完成，明日再来吧。"))
		return
	}
	svc.pushAnswerQuestion(sess, m, ActivityDailyUsed(st, ActivityDailyAnswer))
}

// handleAnswerChoice 处理玩家选择答案（qNum 第几题、chosen 选项下标）。
func (svc *ActivityService) handleAnswerChoice(sess *session, m NPCMenu, qNum, chosen int32) {
	st := sess.actor.State
	q, ok := answerQuestionFor(qNum)
	if !ok {
		return
	}
	_, settled := ActivityProgress(st, ActivityDailyAnswer, 1)

	if ActivityRemaining(st, ActivityDailyAnswer) > 0 {
		feedback := "答错了，继续下一题。"
		if chosen == int32(q.Answer) {
			feedback = "答对了，继续下一题。"
		}
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, feedback))
		svc.pushAnswerQuestion(sess, m, ActivityDailyUsed(st, ActivityDailyAnswer))
		return
	}

	// 第 5 题答完：ActivityProgress 在满额那一刻已结算赏金。
	if settled {
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "今日 5 题已全部完成，获得 5 赏金！"))
	} else {
		svc.sendPacket(sess, BuildNPCTalk(m.Icon, m.Name, m.Title, "今日 5 题已全部完成。"))
	}
}
