package fs2server

import "testing"

// quest_proto_extra_internal_test.go —— 477 奖励面板 / 475 歌词（P0 Task 11）。

func TestBuildRewardPanel(t *testing.T) {
	p := BuildRewardPanel("jq_newM015")
	if payloadPID(p) != 477 {
		t.Fatalf("pid=%d want 477", payloadPID(p))
	}
	id, _ := readStrLE(p, 4)
	if id != "jq_newM015" {
		t.Fatalf("task_id=%q", id)
	}
}

func TestBuildShowLyric(t *testing.T) {
	p := BuildShowLyric("千年之劫", 1)
	if payloadPID(p) != 475 {
		t.Fatalf("pid=%d want 475", payloadPID(p))
	}
	word, _ := readStrLE(p, 4)
	if word != "千年之劫" {
		t.Fatalf("word=%q", word)
	}
}
