package fs2server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// gmHTTPFixture 起一个绑定路由的 GM HTTP 测试服务，players 指向临时目录。
func gmHTTPFixture(t *testing.T) (*Server, *http.ServeMux, string) {
	t.Helper()
	ensureItemMetaForTest(t)
	dir := t.TempDir()
	s := &Server{
		Cfg:     &ServerConfig{PlayersDir: dir},
		RpcCfg:  mailTestCfg(t),
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	mux := http.NewServeMux()
	s.RegisterGmHTTP(mux)
	return s, mux, dir
}

// TestGmHTTPItems 搜索端点：命中返回非空数组，每项含 cType/name。
func TestGmHTTPItems(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	_ = s
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/api/items?q="+strings.ReplaceAll("宝盒", "", "%20"), nil)
	req.URL.RawQuery = "q=%E5%AE%9D%E7%9B%92&limit=20" // 宝盒
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var items []GmItem
	if err := json.Unmarshal(rec.Body.Bytes(), &items); err != nil {
		t.Fatalf("json: %v body=%s", err, rec.Body.String())
	}
	if len(items) == 0 {
		t.Fatal("搜宝盒应命中")
	}
	if items[0].CType == "" || items[0].Name == "" {
		t.Fatalf("结果缺 cType/name: %+v", items[0])
	}
}

// TestGmHTTPSendOffline 批量发放给离线角色 → ok 含该 uid，存档 Mailbox 多一封。
func TestGmHTTPSendOffline(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	_ = s
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uids":[100003],"cType":"ZH00594","amount":5,"from":"系统","subject":"补偿","body":"请查收"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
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
		t.Fatalf("json: %v", err)
	}
	if len(resp.Ok) != 1 || resp.Ok[0] != uid {
		t.Fatalf("ok 应含 %d: %+v", uid, resp)
	}
	// 存档校验。
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Mailbox) != 1 || len(st.Mailbox[0].Attach) != 1 || st.Mailbox[0].Attach[0].CType != "ZH00594" {
		t.Fatalf("离线投递未落盘: %+v", st.Mailbox)
	}
}

// TestGmHTTPSendMissingRole 发放给不存在角色 → fail 含 reason。
func TestGmHTTPSendMissingRole(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	body := `{"uids":[999999],"cType":"RW01001","amount":1,"from":"系统","subject":"s","body":"b"}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	var resp struct {
		Fail []struct {
			UID    uint32 `json:"uid"`
			Reason string `json:"reason"`
		} `json:"fail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Fail) != 1 || resp.Fail[0].UID != 999999 || resp.Fail[0].Reason == "" {
		t.Fatalf("fail 应含 999999 及原因: %+v", resp)
	}
}

// TestGmHTTPRoot 首页返回 HTML 控制台。
func TestGmHTTPRoot(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "text/html") {
		t.Fatalf("Content-Type 应含 text/html，实得 %s", ct)
	}
	if !strings.Contains(rec.Body.String(), "GM") {
		t.Fatal("首页应含 GM 控制台标记")
	}
}

// TestGmHTTPSendRejectsNonJSON 非 JSON Content-Type 的 POST 应被拒（挡跨站简单请求 CSRF）。
func TestGmHTTPSendRejectsNonJSON(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	// text/plain 等简单请求不触发 CORS 预检，是 CSRF 的典型载体，必须拒。
	body := `{"uids":[100003],"cType":"RW01001","amount":1}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "text/plain")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("text/plain 应 415，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestGmHTTPSendBadRequest 缺 cType → 400。
func TestGmHTTPSendBadRequest(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	body := `{"uids":[100003],"amount":1}`
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/send", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 cType 应 400，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}
