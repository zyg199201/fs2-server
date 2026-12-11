package fs2server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// gmSkillFixture 建一个已学两个技能的离线角色（技能 id 末位是等级）。
func gmSkillFixture(t *testing.T, uid uint32, skills ...uint32) (*Server, *http.ServeMux, string) {
	t.Helper()
	s, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", Skills: append([]uint32(nil), skills...)}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	return s, mux, dir
}

// gmSkillHas 判断是否已学某技能 id。
func gmSkillHas(st *PlayerState, id uint32) bool {
	for _, s := range st.Skills {
		if s == id {
			return true
		}
	}
	return false
}

// TestGmSkillLearn learn：新增技能；同 base 旧等级被替换（不重复）。
func TestGmSkillLearn(t *testing.T) {
	const uid = uint32(100070)
	// 已学 1110101（base 111010，等级 1）；再学 1110102（同 base 等级 2）应替换。
	_, mux, dir := gmSkillFixture(t, uid, 1110101)
	body := `{"uid":100070,"op":"learn","skillId":1110102}`
	rec := gmOpsPost(t, mux, "/api/player/skill", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if !gmSkillHas(st, 1110102) {
		t.Fatalf("learn 后应含 1110102: %v", st.Skills)
	}
	if gmSkillHas(st, 1110101) {
		t.Fatalf("同 base 旧等级 1110101 应被替换: %v", st.Skills)
	}
}

// TestGmSkillLearnDedup 重复 learn 同一 id → 不重复入列表。
func TestGmSkillLearnDedup(t *testing.T) {
	const uid = uint32(100071)
	_, mux, dir := gmSkillFixture(t, uid, 1110101)
	body := `{"uid":100071,"op":"learn","skillId":1110101}`
	if rec := gmOpsPost(t, mux, "/api/player/skill", body, true); rec.Code != http.StatusOK {
		t.Fatalf("learn 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if n := len(st.Skills); n != 1 {
		t.Fatalf("重复 learn 应去重，实得 %d 条: %v", n, st.Skills)
	}
}

// TestGmSkillForget forget：移除已学技能；未学 → 报错。
func TestGmSkillForget(t *testing.T) {
	const uid = uint32(100072)
	_, mux, dir := gmSkillFixture(t, uid, 1110101, 2220101)
	body := `{"uid":100072,"op":"forget","skillId":1110101}`
	if rec := gmOpsPost(t, mux, "/api/player/skill", body, true); rec.Code != http.StatusOK {
		t.Fatalf("forget 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if gmSkillHas(st, 1110101) {
		t.Fatalf("forget 后不应含 1110101: %v", st.Skills)
	}
	if !gmSkillHas(st, 2220101) {
		t.Fatalf("其它技能应保留: %v", st.Skills)
	}
	// forget 未学的 → 报错。
	body2 := `{"uid":100072,"op":"forget","skillId":9999999}`
	rec := gmOpsPost(t, mux, "/api/player/skill", body2, true)
	if rec.Code == http.StatusOK {
		t.Fatalf("forget 未学技能应报错: %s", rec.Body.String())
	}
}

// TestGmSkillResetOnlineRejected reset 是危险操作：在线 409（须先下线）。
func TestGmSkillResetOnlineRejected(t *testing.T) {
	const uid = uint32(100073)
	st := &PlayerState{UID: uid, Name: "在线", Skills: []uint32{1110101}}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	rec := gmOpsPost(t, mux, "/api/player/skill", `{"uid":100073,"op":"reset"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先下线") {
		t.Fatalf("文案应含「请先下线」: %s", rec.Body.String())
	}
	if len(st.Skills) != 1 {
		t.Fatalf("在线 reset 被拒后技能应不变: %v", st.Skills)
	}
}

// TestGmSkillResetOffline reset 离线：清空全部技能 + 备份回显。
func TestGmSkillResetOffline(t *testing.T) {
	const uid = uint32(100074)
	_, mux, dir := gmSkillFixture(t, uid, 1110101, 2220101, 3330101)
	rec := gmOpsPost(t, mux, "/api/player/skill", `{"uid":100074,"op":"reset"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		OK     bool   `json:"ok"`
		Backup string `json:"backup"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if resp.Backup == "" {
		t.Fatalf("reset 应回显备份路径: %s", rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	if len(st.Skills) != 0 {
		t.Fatalf("reset 后技能应空，实得 %v", st.Skills)
	}
}

// TestGmSkillBadRequests 参数非法 → 400。
func TestGmSkillBadRequests(t *testing.T) {
	const uid = uint32(100075)
	_, mux, _ := gmSkillFixture(t, uid, 1110101)
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100075,"op":"frobnicate"}`},
		{"learn 缺 skillId", `{"uid":100075,"op":"learn"}`},
		{"skillId 为 0", `{"uid":100075,"op":"learn","skillId":0}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/skill", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
