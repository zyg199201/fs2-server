package fs2server

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ---- list ----

// TestGmMailList list 返回快照邮件（在线走深拷贝，不裸读）。
func TestGmMailList(t *testing.T) {
	const uid = uint32(100050)
	st := &PlayerState{UID: uid, Name: "在线"}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, MailItem{
		MailID: 1, Time: time.Now().Unix(), From: "系统", Subject: "补偿", Body: "抱歉",
		Attach: []MailAttach{{AttachID: 1, Type: "4", CType: "RW01001", Amount: 5, Name: "某道具"}},
	})
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)

	rec := gmOpsPost(t, mux, "/api/mail", `{"uid":100050,"op":"list"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var res gmMailListResult
	if err := json.Unmarshal(rec.Body.Bytes(), &res); err != nil {
		t.Fatalf("解码失败: %v body=%s", err, rec.Body.String())
	}
	if !res.OK || res.Count != 1 || len(res.Mails) != 1 {
		t.Fatalf("应返回 1 封: %+v", res)
	}
	if res.Mails[0].Subject != "补偿" || len(res.Mails[0].Attach) != 1 || res.Mails[0].Attach[0].CType != "RW01001" {
		t.Fatalf("邮件内容不对: %+v", res.Mails[0])
	}
}

// ---- send ----

// TestGmMailSendOffline 离线发邮件 → 存档里有邮件（重读校验）。
func TestGmMailSendOffline(t *testing.T) {
	const uid = uint32(100051)
	_, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uid":100051,"op":"send","from":"GM","subject":"活动奖励","body":"请查收","attach":[{"cType":"RW01001","amount":3}]}`
	rec := gmOpsPost(t, mux, "/api/mail", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := gmOpsDecode(t, rec)
	if !res.OK {
		t.Fatalf("应成功: %+v", res)
	}
	saved, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	saved.EnsureMailbox()
	if len(saved.Mailbox) != 1 {
		t.Fatalf("离线发信后应有 1 封，实得 %d", len(saved.Mailbox))
	}
	m := saved.Mailbox[0]
	if m.Subject != "活动奖励" || len(m.Attach) != 1 || m.Attach[0].CType != "RW01001" || m.Attach[0].Amount != 3 {
		t.Fatalf("邮件/附件不对: %+v", m)
	}
}

// TestGmMailSendOnline 在线发邮件 → actor 邮箱入账（DeliverMail 内部走 actor + 推帧）。
func TestGmMailSendOnline(t *testing.T) {
	const uid = uint32(100052)
	st := &PlayerState{UID: uid, Name: "在线"}
	s, mux, _ := gmOpsOnlineFixture(t, uid, st)
	st.EnsureMailbox()

	body := `{"uid":100052,"op":"send","from":"系统","subject":"在线补偿","body":"hi"}`
	rec := gmOpsPost(t, mux, "/api/mail", body, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// DeliverMail 在线走 actor 异步 append，轮询等入账。
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(st.Mailbox) == 1 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if len(st.Mailbox) != 1 {
		t.Fatalf("在线发信后 actor 邮箱应 1 封，实得 %d", len(st.Mailbox))
	}
	if st.Mailbox[0].Subject != "在线补偿" {
		t.Fatalf("标题不对: %+v", st.Mailbox[0])
	}
	_ = s
}

// ---- clear ----

// TestGmMailClearOnlineRejected 在线清空邮箱 → 409（危险操作必须先下线）。
func TestGmMailClearOnlineRejected(t *testing.T) {
	const uid = uint32(100053)
	st := &PlayerState{UID: uid, Name: "在线"}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox, MailItem{MailID: 1, Subject: "x"})
	_, mux, _ := gmOpsOnlineFixture(t, uid, st)

	rec := gmOpsPost(t, mux, "/api/mail", `{"uid":100053,"op":"clear"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "请先下线") {
		t.Fatalf("文案应含「请先下线」: %s", rec.Body.String())
	}
	if len(st.Mailbox) != 1 {
		t.Fatalf("在线清空被拒后邮箱应不变: %d", len(st.Mailbox))
	}
}

// TestGmMailClearOffline 离线清空 → 邮箱空 + 有备份路径回显。
func TestGmMailClearOffline(t *testing.T) {
	const uid = uint32(100054)
	_, mux, dir := gmOpsFixture(t)
	st := &PlayerState{UID: uid, Name: "离线"}
	st.EnsureMailbox()
	st.Mailbox = append(st.Mailbox,
		MailItem{MailID: 1, Subject: "a"},
		MailItem{MailID: 2, Subject: "b"})
	if err := SavePlayer(dir, uid, st); err != nil {
		t.Fatal(err)
	}

	rec := gmOpsPost(t, mux, "/api/mail", `{"uid":100054,"op":"clear"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	// 响应带备份路径（结构含 backup 字段）。
	var resp struct {
		OK     bool   `json:"ok"`
		Backup string `json:"backup"`
		Mode   string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("解码失败: %v", err)
	}
	if resp.Backup == "" {
		t.Fatalf("清空邮箱应回显备份路径: %s", rec.Body.String())
	}
	saved, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	saved.EnsureMailbox()
	if len(saved.Mailbox) != 0 {
		t.Fatalf("离线清空后邮箱应空，实得 %d", len(saved.Mailbox))
	}
}

// TestGmMailBadRequests 参数非法 → 400。
func TestGmMailBadRequests(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	cases := []struct {
		name string
		body string
	}{
		{"缺 uid", `{"op":"list"}`},
		{"未知 op", `{"uid":1,"op":"frobnicate"}`},
		{"send 缺标题", `{"uid":1,"op":"send","body":"x"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := gmOpsPost(t, mux, "/api/mail", c.body, true)
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("应 400，实得 %d body=%s", rec.Code, rec.Body.String())
			}
		})
	}
}
