package fs2server

import (
	"fs2server/internal/config"
	"testing"
)

// quest_side_internal_test.go —— 支线剧情可通性（P2 前置：先让支线真能接、能交）。
//
// 支线不是一条长链：44 个剧情族各自成链，族头 prev=""。所以这里按族头逐条串跑，
// 而不是像主线那样断言「链头唯一」。

func sideQuestIDs() []string {
	out := []string{}
	for _, id := range QuestIDs() {
		if q, ok := QuestByID(id); ok && q.Kind == "side" {
			out = append(out, id)
		}
	}
	return out
}

func TestSideQuestsPresent(t *testing.T) {
	mustLoadRealQuestConfig(t)
	ids := sideQuestIDs()
	if len(ids) < 90 {
		t.Fatalf("支线节点数 %d 偏少，side.json 可能没加载", len(ids))
	}
	for _, id := range ids {
		q, _ := QuestByID(id)
		if len(q.Steps) < 2 {
			t.Fatalf("%s 只有 %d 步", id, len(q.Steps))
		}
		if !q.ClientKnown {
			t.Fatalf("%s 客户端表里有这条，必须 client_known", id)
		}
	}
}

func TestSideFamiliesEachHaveOneHead(t *testing.T) {
	mustLoadRealQuestConfig(t)
	heads := map[string]int{}
	for _, id := range sideQuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			heads[id] = 0
		}
	}
	if len(heads) < 20 {
		t.Fatalf("支线族头只有 %d 个，族划分异常", len(heads))
	}
	// 每个非族头节点都必须能找到它的 prev，且 prev 属于支线（不串到主线）。
	for _, id := range sideQuestIDs() {
		q, _ := QuestByID(id)
		if q.Prev == "" {
			continue
		}
		p, ok := QuestByID(q.Prev)
		if !ok {
			t.Fatalf("%s 的 prev=%q 不存在", id, q.Prev)
		}
		if p.Kind != "side" {
			t.Fatalf("%s 串到了主线 %q", id, q.Prev)
		}
		if p.Next != id {
			t.Fatalf("prev/next 不双向: %s.prev=%s 但 %s.next=%q", id, q.Prev, q.Prev, p.Next)
		}
	}
}

func TestSideQuestsPlayableFromHeads(t *testing.T) {
	mustLoadRealQuestConfig(t)
	srv := NewServer(&config.ServerConfig{PlayersDir: t.TempDir()})
	srv.DisableNPCPush = true
	sess, frames := captureSession(t, srv)
	done := make(chan struct{})
	go func() {
		for {
			select {
			case <-frames:
			case <-done:
				return
			}
		}
	}()
	t.Cleanup(func() { close(done) })

	st := &PlayerState{UID: 21, Level: 60, JIngjie: 5}
	sess.actor = &PlayerActor{UID: 21, State: st}
	NormalizeQuest(st)

	played := 0
	for _, head := range sideHeads() {
		// 逐族把整条支线跑完（每族最多几十环）。
		cur := head
		for cur != "" {
			q, ok := QuestByID(cur)
			if !ok {
				t.Fatalf("支线节点 %q 不存在", cur)
			}
			// 前置未完成时先补完（族内顺序保证上一条已交）。
			srv.Quest().AcceptQuest(sess, cur)
			if st.ActiveQuestID != cur {
				t.Fatalf("接取失败: %s（head=%s）", cur, head)
			}
			rt := st.QuestSlot(cur)
			if rt == nil {
				t.Fatalf("接取未建槽: %s", cur)
			}
			for i := range q.Steps {
				st.MarkQuestStepDone(cur, int32(i))
				if q.Steps[i].Kind == "fight" && q.Steps[i].EnemyCount > 0 {
					st.AddQuestCount(cur, cur, q.Steps[i].EnemyCount)
				}
				if q.Steps[i].Kind == "collect" && q.Steps[i].Count > 0 {
					st.AddQuestCount(cur, cur+"__"+q.Steps[i].ItemID, q.Steps[i].Count)
				}
			}
			rt.Step = int32(len(q.Steps) - 1)
			srv.Quest().FinishQuest(sess, cur)
			if !st.CompletedQuests[cur] {
				t.Fatalf("交付失败: %s", cur)
			}
			played++
			cur = q.Next
			if played > len(sideQuestIDs())+5 {
				t.Fatal("支线链条疑似成环")
			}
		}
	}
	if played != len(sideQuestIDs()) {
		t.Fatalf("串跑 %d 条 != 支线总数 %d（有族没跑或重复跑）", played, len(sideQuestIDs()))
	}
}

func sideHeads() []string {
	var out []string
	for _, id := range sideQuestIDs() {
		if q, _ := QuestByID(id); q.Prev == "" {
			out = append(out, id)
		}
	}
	return out
}
