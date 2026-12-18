package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/config"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// gmhttp_v2_internal_test.go —— V2（发放台批量 / 审计查询 / 账号）的端点单测。
// 只测新口径与兼容性，角色页写操作的老测试仍留在 gmhttp_internal_test.go。

// TestGmHTTPSendBatchItems 一次发 2 件给 1 个离线角色：每人一封邮件、附件 2 条、一条汇总审计。
func TestGmHTTPSendBatchItems(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uids":[100003],"items":[{"cType":"ZH00594","amount":5},{"cType":"YP02022","amount":2}],
	          "from":"系统","subject":"补偿","body":"请查收"}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Ok    []uint32 `json:"ok"`
		Items []struct {
			CType     string `json:"cType"`
			Amount    uint32 `json:"amount"`
			Delivered int    `json:"delivered"`
		} `json:"items"`
		Mode string `json:"mode"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Ok) != 1 || resp.Ok[0] != uid {
		t.Fatalf("ok 应含 %d: %+v", uid, resp)
	}
	if len(resp.Items) != 2 || resp.Items[0].Delivered != 1 || resp.Items[1].Delivered != 1 {
		t.Fatalf("逐件投递数不对: %+v", resp.Items)
	}
	if resp.Mode != "mail" {
		t.Fatalf("mode=%q", resp.Mode)
	}

	// 关键语义：每人一封，不是每件一封。
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Mailbox) != 1 {
		t.Fatalf("应只有 1 封邮件，实得 %d", len(st.Mailbox))
	}
	if len(st.Mailbox[0].Attach) != 2 {
		t.Fatalf("应有 2 条附件，实得 %d: %+v", len(st.Mailbox[0].Attach), st.Mailbox[0].Attach)
	}
	if st.Mailbox[0].Attach[0].CType != "ZH00594" || st.Mailbox[0].Attach[1].CType != "YP02022" {
		t.Fatalf("附件顺序/内容不对: %+v", st.Mailbox[0].Attach)
	}

	list := s.GM().GmAuditList(5)
	if len(list) != 1 || list[0].Detail != "ZH00594×5, YP02022×2" || !list[0].OK {
		t.Fatalf("汇总审计不符: %+v", list)
	}
}

// TestGmHTTPSendBatchLimit 超过件数/组合上限要 400 且中文原因。
func TestGmHTTPSendBatchLimit(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)

	parts := make([]string, 0, gmSendMaxItems+1)
	for i := 0; i < gmSendMaxItems+1; i++ {
		parts = append(parts, fmt.Sprintf(`{"cType":"RW%05d","amount":1}`, i))
	}
	body := `{"uids":[100003],"items":[` + strings.Join(parts, ",") + `]}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超件数应 400，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "最多") {
		t.Fatalf("错误信息应可读: %s", rec.Body.String())
	}

	// uids × items 超上限。
	uids := make([]string, 0, 501)
	for i := 0; i < 501; i++ {
		uids = append(uids, fmt.Sprint(100000+i))
	}
	body = `{"uids":[` + strings.Join(uids, ",") + `],"items":[{"cType":"RW01001","amount":1}]}`
	rec = httptest.NewRecorder()
	req = gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("超人数应 400，实得 %d", rec.Code)
	}
}

// TestGmHTTPSendMergesDuplicates 同 cType 重复出现要合并成一件（避免发两封口径）。
func TestGmHTTPSendMergesDuplicates(t *testing.T) {
	_, mux, dir := gmHTTPFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uids":[100003,100003],"items":[{"cType":"ZH00594","amount":2},{"cType":"ZH00594","amount":3}]}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Mailbox) != 1 || len(st.Mailbox[0].Attach) != 1 || st.Mailbox[0].Attach[0].Amount != 5 {
		t.Fatalf("应合并为 1 封 1 附件 ×5: %+v", st.Mailbox)
	}
}

// TestGmHTTPSendBagSkipsOffline 直发背包对离线角色记失败（不静默丢）。
func TestGmHTTPSendBagSkipsOffline(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	s.GrantBagItemFn = func(uint32, string, uint32) error {
		return fmt.Errorf("角色不在线，无法直发背包")
	}
	body := `{"uids":[100003],"items":[{"cType":"ZH00594","amount":1}],"mode":"bag"}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Ok   []uint32 `json:"ok"`
		Fail []struct {
			UID    uint32 `json:"uid"`
			Reason string `json:"reason"`
		} `json:"fail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Ok) != 0 || len(resp.Fail) != 1 || resp.Fail[0].UID != uid {
		t.Fatalf("离线直发应进 fail: %+v", resp)
	}
	if !strings.Contains(resp.Fail[0].Reason, "不在线") {
		t.Fatalf("原因应可读: %q", resp.Fail[0].Reason)
	}
}

// TestGmHTTPAuditQuery 审计查询的动作/uid/结果/关键字过滤与 total。
func TestGmHTTPAuditQuery(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	s.GM().GmAuditAppend(GmAuditEntry{Action: "send(mail)", Target: "100003", Detail: "ZH00594×1", OK: true})
	s.GM().GmAuditAppend(GmAuditEntry{Action: "set_yuanbao", Target: "100004", Detail: "mode=offline", OK: false})
	s.GM().GmAuditAppend(GmAuditEntry{Action: "send(bag)", Target: "100005", Detail: "YP02022×2", OK: true})

	cases := []struct {
		query       string
		wantTotal   int
		wantEntries int
		wantFirst   string
	}{
		{"?ok=1", 2, 2, "send(bag)"},
		{"?uid=100004", 1, 1, "set_yuanbao"},
		{"?action=send", 2, 2, "send(bag)"},
		{"?q=offline", 1, 1, "set_yuanbao"},
		{"?limit=1", 3, 1, "send(bag)"},
	}
	for _, c := range cases {
		rec := httptest.NewRecorder()
		req := gmAuthedReq(http.MethodGet, "/api/audit"+c.query, "")
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status=%d", c.query, rec.Code)
		}
		var resp struct {
			Entries []GmAuditEntry `json:"entries"`
			Total   int            `json:"total"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
			t.Fatalf("%s json: %v", c.query, err)
		}
		if resp.Total != c.wantTotal {
			t.Fatalf("%s total=%d want %d", c.query, resp.Total, c.wantTotal)
		}
		if len(resp.Entries) != c.wantEntries {
			t.Fatalf("%s 条数=%d want %d", c.query, len(resp.Entries), c.wantEntries)
		}
		if len(resp.Entries) == 0 || resp.Entries[0].Action != c.wantFirst {
			t.Fatalf("%s 首条应为 %s: %+v", c.query, c.wantFirst, resp.Entries)
		}
	}
}

// TestGmHTTPAccounts 账号列表：按 UMS 归组角色，含在线标记，不泄露密码。
func TestGmHTTPAccounts(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	s.Accounts = map[string]*Account{
		"ceshi01": {UMS: "ceshi01", Password: "123456", UMSType: 1},
		"ceshi02": {UMS: "ceshi02", Password: "123456", UMSType: 1},
	}
	st := &PlayerState{UID: 100003, Name: "测试1", Level: 10, UMS: "ceshi01"}
	if err := SavePlayer(dir, 100003, st); err != nil {
		t.Fatal(err)
	}
	s.SetPlayer(100003, st)

	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodGet, "/api/accounts", "")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	if strings.Contains(rec.Body.String(), "123456") || strings.Contains(rec.Body.String(), "password") {
		t.Fatalf("响应不应含密码字段: %s", rec.Body.String())
	}
	var list []gmAccountView
	if err := json.Unmarshal(rec.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list) != 2 {
		t.Fatalf("应 2 个账号: %+v", list)
	}
	if list[0].UMS != "ceshi01" || list[0].RoleCount != 1 || list[0].Roles[0].Name != "测试1" {
		t.Fatalf("ceshi01 归组不对: %+v", list[0])
	}

	// 角色名搜索。
	rec = httptest.NewRecorder()
	req = gmAuthedReq(http.MethodGet, "/api/accounts?q=%E6%B5%8B%E8%AF%951", "")
	mux.ServeHTTP(rec, req)
	var filtered []gmAccountView
	if err := json.Unmarshal(rec.Body.Bytes(), &filtered); err != nil {
		t.Fatal(err)
	}
	if len(filtered) != 1 || filtered[0].UMS != "ceshi01" {
		t.Fatalf("角色名搜索应只命中 ceshi01: %+v", filtered)
	}
}

// TestGmHTTPAccountPassword 改密落盘 + 未知账号 + 短密码。
func TestGmHTTPAccountPassword(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	s.Accounts = map[string]*Account{"ceshi01": {UMS: "ceshi01", Password: "123456", UMSType: 1}}

	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/account/password", `{"ums":"ceshi01","password":"abc"}`)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("短密码应 400，实得 %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = gmAuthedReq(http.MethodPost, "/api/account/password", `{"ums":"nobody","password":"abcd1234"}`)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("未知账号应 404，实得 %d", rec.Code)
	}

	rec = httptest.NewRecorder()
	req = gmAuthedReq(http.MethodPost, "/api/account/password", `{"ums":"ceshi01","password":"newpass8"}`)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("改密应 200，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if s.Accounts["ceshi01"].Password != "newpass8" {
		t.Fatalf("内存里的密码未更新: %q", s.Accounts["ceshi01"].Password)
	}
	// 落盘校验：从磁盘重新加载。
	s.Accounts = map[string]*Account{}
	if err := s.LoadAccounts(); err != nil {
		t.Fatal(err)
	}
	if got := s.Accounts["ceshi01"]; got == nil || got.Password != "newpass8" {
		t.Fatalf("磁盘密码未更新: %+v", got)
	}
	list := s.GM().GmAuditList(5)
	found := false
	for _, e := range list {
		if e.Action == "account.pwd" && e.Target == "ceshi01" && e.OK {
			found = true
		}
	}
	if !found {
		t.Fatalf("改密应写审计: %+v", list)
	}
	_ = dir
}

// TestGmHTTPAccountPasswordSaveFailureKeepsMemory 落盘失败时内存密码不能被提前改写，
// 返回 500 且审计记 OK=false；落盘成功才切换内存。
func TestGmHTTPAccountPasswordSaveFailureKeepsMemory(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	s.Accounts = map[string]*Account{"ceshi01": {UMS: "ceshi01", Password: "123456", UMSType: 1}}

	blocked := filepath.Join(dir, "accounts-blocked")
	if err := os.WriteFile(blocked, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	s.Cfg.AccountsDir = blocked

	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/account/password", `{"ums":"ceshi01","password":"newpass8"}`)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("落盘失败应 500，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	if got := s.Accounts["ceshi01"].Password; got != "123456" {
		t.Fatalf("落盘失败后内存密码应保持原值 123456，实得 %q", got)
	}
	list := s.GM().GmAuditList(10)
	found := false
	for _, e := range list {
		if e.Action == "account.pwd" && e.Target == "ceshi01" && !e.OK {
			found = true
		}
	}
	if !found {
		t.Fatalf("落盘失败应写 account.pwd OK=false 审计: %+v", list)
	}
}

// TestDeliverMailOfflineSyncsMemory 离线投递必须同步内存表：否则登录（只读内存）收不到。
func TestDeliverMailOfflineSyncsMemory(t *testing.T) {
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir},
		RpcCfg:  mailTestCfg(t),
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	stale, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	s.SetPlayer(uid, stale) // 模拟启动时扫盘进内存的旧态（邮箱为空）

	if err := s.Mail().DeliverMail(uid, "补偿", "请查收", "系统", nil); err != nil {
		t.Fatal(err)
	}
	got := s.PlayerOf(uid)
	if got == nil || len(got.Mailbox) != 1 {
		t.Fatalf("内存表未同步邮件（登录会收不到）: %+v", got)
	}
}
