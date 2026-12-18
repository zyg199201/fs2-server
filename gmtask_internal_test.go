package fs2server

import (
	"net/http"
	"strings"
	"testing"
)

// TestGmTaskResetNewbie reset_newbie：序章字段归零 + 回初始场景。
func TestGmTaskResetNewbie(t *testing.T) {
	const uid = uint32(100110)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线",
		QuestState: QuestState{NewbieStage: 6, NewbieStep: 2, NewbieCount: 3, NewbieKillMask: 0b111}, SceneState: SceneState{SceneID: 1002, PosX: 483, PosY: 330}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100110,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if re.NewbieStage != 0 || re.NewbieStep != 0 || re.NewbieCount != 0 || re.NewbieKillMask != 0 {
		t.Fatalf("reset_newbie 后序章字段应归零: stage=%d step=%d count=%d mask=%d",
			re.NewbieStage, re.NewbieStep, re.NewbieCount, re.NewbieKillMask)
	}
	if re.SceneID != 1001 || re.PosX != 148 || re.PosY != 210 {
		t.Fatalf("reset_newbie 后应回 1001(148,210): scene=%d pos=(%d,%d)", re.SceneID, re.PosX, re.PosY)
	}
}

// TestGmTaskResetNewbieOnlineRejected 在线 reset_newbie → 409（危险操作）。
func TestGmTaskResetNewbieOnlineRejected(t *testing.T) {
	const uid = uint32(100111)
	st := &PlayerState{UID: uid, Name: "在线", QuestState: QuestState{NewbieStage: 5}}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100111,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先下线") {
		t.Fatalf("文案应含「请先下线」: %s", rec.Body.String())
	}
	if st.NewbieStage != 5 {
		t.Fatalf("在线 reset 被拒后阶段应不变: %d", st.NewbieStage)
	}
}

// TestGmTaskSkipNewbie skip_newbie：阶段推进（6 → 7）。
func TestGmTaskSkipNewbie(t *testing.T) {
	const uid = uint32(100112)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", QuestState: QuestState{NewbieStage: 6, NewbieStep: 0}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100112,"op":"skip_newbie"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("skip_newbie 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if re.NewbieStage != 7 {
		t.Fatalf("skip 后阶段应 7，实得 %d", re.NewbieStage)
	}
}

// TestGmTaskSkipNewbieClamp skip_newbie 到已完成（18）后不再前进。
func TestGmTaskSkipNewbieClamp(t *testing.T) {
	const uid = uint32(100113)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", QuestState: QuestState{NewbieStage: 18}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100113,"op":"skip_newbie"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("skip_newbie 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if re.NewbieStage != 18 {
		t.Fatalf("已完成(18)后 skip 不应再前进，实得 %d", re.NewbieStage)
	}
}

// TestGmTaskResetQuest reset_quest：清空斩妖任务（QuestID/ZhanmoKills/ZhanmoNeed）。
func TestGmTaskResetQuest(t *testing.T) {
	const uid = uint32(100114)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", QuestState: QuestState{QuestID: "zhixian_zyM001", ZhanmoKills: 3, ZhanmoNeed: 5}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100114,"op":"reset_quest"}`, true); rec.Code != http.StatusOK {
		t.Fatalf("reset_quest 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if re.QuestID != "" || re.ZhanmoKills != 0 || re.ZhanmoNeed != 0 {
		t.Fatalf("reset_quest 后应清空: quest=%q kills=%d need=%d", re.QuestID, re.ZhanmoKills, re.ZhanmoNeed)
	}
}

// TestGmTaskResetQuestOnlineRejected 在线 reset_quest → 409。
func TestGmTaskResetQuestOnlineRejected(t *testing.T) {
	const uid = uint32(100115)
	st := &PlayerState{UID: uid, Name: "在线", QuestState: QuestState{QuestID: "x", ZhanmoKills: 2}}
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100115,"op":"reset_quest"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestGmTaskSetZhanmo set_zhanmo：设斩妖击杀数。
func TestGmTaskSetZhanmo(t *testing.T) {
	const uid = uint32(100116)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线", QuestState: QuestState{ZhanmoKills: 0, ZhanmoNeed: 5}}
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/task", `{"uid":100116,"op":"set_zhanmo","value":4}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_zhanmo 应成功: %d %s", rec.Code, rec.Body.String())
	}
	re := gmBagLoad(t, dir, uid)
	if re.ZhanmoKills != 4 {
		t.Fatalf("ZhanmoKills=%d want 4", re.ZhanmoKills)
	}
}

// TestGmTaskBadRequests 参数非法 → 400。
func TestGmTaskBadRequests(t *testing.T) {
	const uid = uint32(100117)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100117,"op":"frobnicate"}`},
		{"set_zhanmo 负值", `{"uid":100117,"op":"set_zhanmo","value":-1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/task", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
