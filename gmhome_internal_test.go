package fs2server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

// gmU64 把 int64 转成十进制字符串（拼请求体用）。
func gmU64(v int64) string { return fmt.Sprintf("%d", v) }

// TestGmHomeSetGrade set_grade：设家园等级（越界钳到 HomeGradeMax）。
func TestGmHomeSetGrade(t *testing.T) {
	const uid = uint32(100100)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	if rec := gmOpsPost(t, mux, "/api/player/home", `{"uid":100100,"op":"set_grade","value":5}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_grade 应成功: %d %s", rec.Code, rec.Body.String())
	}
	st := gmBagLoad(t, dir, uid)
	st.NormalizeHome()
	if st.Home.Grade != 5 {
		t.Fatalf("Grade=%d want 5", st.Home.Grade)
	}
	// 越界大值 → 钳到上限（不报错）。
	if rec := gmOpsPost(t, mux, "/api/player/home", `{"uid":100100,"op":"set_grade","value":99999}`, true); rec.Code != http.StatusOK {
		t.Fatalf("set_grade 越界应成功(钳制): %d %s", rec.Code, rec.Body.String())
	}
	st = gmBagLoad(t, dir, uid)
	st.NormalizeHome()
	if max := HomeGradeMax(); max > 0 && st.Home.Grade != max {
		t.Fatalf("等级应钳到上限 %d，实得 %d", max, st.Home.Grade)
	}
}

// TestGmHomeSetExpLingqiServants set_exp/set_lingqi/set_servants 各设一个值。
// 注意：设 exp 会经 NormalizeHome→checkHomeLevelUp 结算升级（正确游戏行为），
// 所以这里取一个**小于升 1 级所需**的经验值，确保不触发升级、能按原值断言。
func TestGmHomeSetExpLingqiServants(t *testing.T) {
	const uid = uint32(100101)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	rules := HomeRule()
	if rules == nil || rules.GradeExpBase <= 1 {
		t.Skip("家园规则未加载或 GradeExpBase 异常，跳过 set_exp 断言")
	}
	safeExp := rules.GradeExpBase - 1 // 小于 1 级升 2 级所需，不触发升级
	for _, body := range []string{
		`{"uid":100101,"op":"set_exp","value":` + gmU64(safeExp) + `}`,
		`{"uid":100101,"op":"set_lingqi","value":200}`,
		`{"uid":100101,"op":"set_servants","value":6}`,
	} {
		if rec := gmOpsPost(t, mux, "/api/player/home", body, true); rec.Code != http.StatusOK {
			t.Fatalf("%s 应成功: %d %s", body, rec.Code, rec.Body.String())
		}
	}
	st := gmBagLoad(t, dir, uid)
	st.NormalizeHome()
	if st.Home.Exp != safeExp {
		t.Fatalf("Exp=%d want %d", st.Home.Exp, safeExp)
	}
	if st.Home.Lingqi != 200 {
		t.Fatalf("Lingqi=%d want 200", st.Home.Lingqi)
	}
	if st.Home.Servants != 6 {
		t.Fatalf("Servants=%d want 6", st.Home.Servants)
	}
}

// TestGmHomeResetOnlineRejected reset 危险操作：在线 409。
func TestGmHomeResetOnlineRejected(t *testing.T) {
	const uid = uint32(100102)
	st := &PlayerState{UID: uid, Name: "在线"}
	st.Home.Grade = 5
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)
	rec := gmOpsPost(t, mux, "/api/player/home", `{"uid":100102,"op":"reset"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先下线") {
		t.Fatalf("文案应含「请先下线」: %s", rec.Body.String())
	}
	if st.Home.Grade != 5 {
		t.Fatalf("在线 reset 被拒后家园应不变: grade=%d", st.Home.Grade)
	}
}

// TestGmHomeResetOffline reset 离线：家园回初始态 + 备份回显。
func TestGmHomeResetOffline(t *testing.T) {
	const uid = uint32(100103)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	st.Home.Grade = 8
	st.Home.Exp = 9999
	st.Home.Lingqi = 500
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/home", `{"uid":100103,"op":"reset"}`, true)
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
	re := gmBagLoad(t, dir, uid)
	re.NormalizeHome()
	if re.Home.Grade != 1 || re.Home.Exp != 0 {
		t.Fatalf("reset 后应回初始态: grade=%d exp=%d", re.Home.Grade, re.Home.Exp)
	}
}

// TestGmHomeBadRequests 参数非法 → 400。
func TestGmHomeBadRequests(t *testing.T) {
	const uid = uint32(100104)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name string
		body string
	}{
		{"未知 op", `{"uid":100104,"op":"frobnicate"}`},
		{"set_grade 零值", `{"uid":100104,"op":"set_grade","value":0}`},
		{"set_lingqi 负值", `{"uid":100104,"op":"set_lingqi","value":-1}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/player/home", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
