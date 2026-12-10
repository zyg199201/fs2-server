package fs2server

// home_comment_internal_test.go —— 庭院留言评分（§14，1185/1204）。
// 覆盖：追加不覆盖、50 条上限挤最旧、home_key 编解码、字段结构。

import (
	"strconv"
	"testing"
)

func TestHomeCommentKeyRoundTrip(t *testing.T) {
	for _, uid := range []uint32{1, 96001, 4294967295} {
		key := HomeCommentKey(uid)
		got, ok := ParseHomeCommentKey(key)
		if !ok || got != uid {
			t.Fatalf("home_key 往返失败: uid=%d key=%q got=%d ok=%v", uid, key, got, ok)
		}
	}
	for _, bad := range []string{"", "abc", "-1", "12x", "4294967296"} {
		if _, ok := ParseHomeCommentKey(bad); ok {
			t.Fatalf("非法 home_key 应拒绝: %q", bad)
		}
	}
}

func TestHomeAddComment(t *testing.T) {
	st := newHomeTestState()
	st.Home.Comments = nil

	if err := HomeAddComment(st, 1001, "甲", 5, "很好", 1700000000); err != "" {
		t.Fatalf("留言失败: %s", err)
	}
	if err := HomeAddComment(st, 1001, "甲", 7, "又来", 1700000100); err != "" {
		t.Fatalf("重复留言失败: %s", err)
	}
	if len(st.Home.Comments) != 2 {
		t.Fatalf("应追加不覆盖，实际 %d 条", len(st.Home.Comments))
	}
	first := st.Home.Comments[0]
	if first.UID != 1001 || first.Name != "甲" || first.Count != 5 || first.Comment != "很好" || first.Time != 1700000000 {
		t.Fatalf("首条留言字段错: %+v", first)
	}
	last := st.Home.Comments[len(st.Home.Comments)-1]
	if last.Count != 7 || last.Comment != "又来" {
		t.Fatalf("末条留言字段错: %+v", last)
	}
}

func TestHomeAddCommentCap(t *testing.T) {
	st := newHomeTestState()
	const cap = 50
	for i := 1; i <= cap+3; i++ {
		if err := HomeAddComment(st, uint32(1000+i), "访客", 3, "留言", int64(1700000000+i)); err != "" {
			t.Fatalf("第 %d 条留言失败: %s", i, err)
		}
	}
	if len(st.Home.Comments) != cap {
		t.Fatalf("上限 %d 条，实际 %d 条", cap, len(st.Home.Comments))
	}
	// 最旧 3 条（1001/1002/1003）被挤掉，最新一条是 10053。
	if st.Home.Comments[0].UID != 1004 {
		t.Fatalf("最旧应被挤掉，首条 UID=%d want 1004", st.Home.Comments[0].UID)
	}
	if st.Home.Comments[cap-1].UID != 1000+cap+3 {
		t.Fatalf("末条 UID=%d want %d", st.Home.Comments[cap-1].UID, 1000+cap+3)
	}
}

func TestHomeCommentReject(t *testing.T) {
	st := newHomeTestState()
	cases := []struct {
		name    string
		comment string
		count   int32
		want    string
	}{
		{"空留言", "", 3, "留言内容不能为空"},
		{"零分", "不错", 0, "请给出 1-7 星评分"},
		{"超星", "不错", 8, "请给出 1-7 星评分"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := HomeAddComment(st, 1001, "甲", tc.count, tc.comment, 1700000000); err != tc.want {
				t.Fatalf("拒绝提示=%q want %q", err, tc.want)
			}
		})
	}
	if len(st.Home.Comments) != 0 {
		t.Fatalf("拒绝路径不应写入留言，实际 %d 条", len(st.Home.Comments))
	}
}

func TestHomeCommentKeyUsesDecimal(t *testing.T) {
	// 明确锁死 home_key 编码为十进制字符串（客户端原样回传，服务端定编码）。
	if got := strconv.FormatUint(uint64(96001), 10); got != HomeCommentKey(96001) {
		t.Fatalf("home_key 编码不是十进制: %q", HomeCommentKey(96001))
	}
}

// TestHomeCommentApplyMsg 验证留言在目标 actor 内写入并落盘。
func TestHomeCommentApplyMsg(t *testing.T) {
	dir := t.TempDir()
	host := newHomeTestState()
	host.UID = 88001
	actor := &PlayerActor{UID: host.UID, State: host, PlayersDir: dir}

	HomeCommentApplyMsg{Comment: HomeComment{
		Name: "访客甲", UID: 12345, Count: 6, Comment: "不错", Time: 1700000000,
	}}.Apply(host, actor)

	if len(host.Home.Comments) != 1 {
		t.Fatalf("Apply 未写入留言: %+v", host.Home.Comments)
	}
	c := host.Home.Comments[0]
	if c.UID != 12345 || c.Count != 6 || c.Comment != "不错" {
		t.Fatalf("Apply 留言字段错: %+v", c)
	}
	got, err := LoadPlayer(dir, host.UID)
	if err != nil || len(got.Home.Comments) != 1 || got.Home.Comments[0].UID != 12345 {
		t.Fatalf("Apply 未落盘: got=%+v err=%v", got, err)
	}
}
