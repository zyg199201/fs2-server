package fs2server

import (
	"testing"
)

// activity_answer_internal_test.go —— 每日答题(42)降级版：题库、每日选题、满额结算。

func TestAnswerQuestionBankLoads(t *testing.T) {
	qs, err := LoadAnswerQuestions()
	if err != nil {
		t.Fatalf("载入题库失败: %v", err)
	}
	if len(qs) < 5 {
		t.Fatalf("题库应 >=5 题，实得 %d", len(qs))
	}
	for i, q := range qs {
		if q.Q == "" || len(q.Options) != 4 {
			t.Fatalf("第 %d 题格式异常: %+v", i, q)
		}
		if q.Answer < 0 || q.Answer >= len(q.Options) {
			t.Fatalf("第 %d 题答案下标越界: %d", i, q.Answer)
		}
	}
}

func TestAnswerQuestionStableWithinDay(t *testing.T) {
	if _, ok := answerQuestionFor(0); !ok {
		t.Fatal("answerQuestionFor(0) 应命中题库")
	}
	a0, _ := answerQuestionFor(0)
	b0, _ := answerQuestionFor(0)
	if a0.Q != b0.Q {
		t.Fatal("同一天同一题号应返回同一题")
	}
	// 题库 >=5 题时，同一天 5 个题号不应重复。
	seen := map[string]bool{}
	for i := int32(0); i < answerPerDay; i++ {
		q, ok := answerQuestionFor(i)
		if !ok {
			t.Fatalf("第 %d 题应命中", i)
		}
		if seen[q.Q] {
			t.Fatalf("当天第 %d 题与前面重复: %q", i, q.Q)
		}
		seen[q.Q] = true
	}
}

// TestAnswerFiveQuestionsSettlesOnce 答满 5 题：面板 5/5、赏金 +5 只发一次、第 6 次不重复结算。
func TestAnswerFiveQuestionsSettlesOnce(t *testing.T) {
	st := &PlayerState{UID: 81, Level: 20}
	NormalizeActivityDaily(st)

	for i := 0; i < 5; i++ {
		_, settled := ActivityProgress(st, ActivityDailyAnswer, 1)
		if i == 4 && !settled {
			t.Fatal("第 5 题应触发结算")
		}
		if i < 4 && settled {
			t.Fatal("未满 5 题不应结算")
		}
	}
	if got := ActivityDailyUsed(st, ActivityDailyAnswer); got != 5 {
		t.Fatalf("答题面板应 5/5，实得 %d", got)
	}
	if st.LiliangToday != 5 {
		t.Fatalf("答题满额应 +5 赏金，实得 %d", st.LiliangToday)
	}
	if ActivityRemaining(st, ActivityDailyAnswer) != 0 {
		t.Fatal("答满后剩余次数应为 0")
	}

	// 第 6 次：钳制到 5，赏金不重复发。
	after, settled := ActivityProgress(st, ActivityDailyAnswer, 1)
	if settled {
		t.Fatal("满额后重复答题不应再结算赏金")
	}
	if after != 5 {
		t.Fatalf("满额后计数应钳制到 5，实得 %d", after)
	}
	if st.LiliangToday != 5 {
		t.Fatalf("满额后赏金不应重复发，实得 %d", st.LiliangToday)
	}
}
