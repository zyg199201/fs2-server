package fs2server

import (
	"encoding/json"
	"fs2server/internal/assets"
	"fs2server/internal/config"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// errBagGrantStub 是测试里模拟 GrantBagItemFn 失败用的错误类型。
type errBagGrantStub string

func (e errBagGrantStub) Error() string { return string(e) }

// gmTestToken 是测试 fixture 统一使用的 GM 口令。
const gmTestToken = "test-token-1234"

// gmHTTPFixture 起一个绑定路由的 GM HTTP 测试服务，players 指向临时目录。
func gmHTTPFixture(t *testing.T) (*Server, *http.ServeMux, string) {
	t.Helper()
	ensureItemMetaForTest(t)
	dir := t.TempDir()
	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir, AccountsDir: dir, GmToken: gmTestToken},
		RpcCfg:  mailTestCfg(t),
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}
	mux := http.NewServeMux()
	s.GM().RegisterGmHTTP(mux)
	return s, mux, dir
}

// gmAuthedReq 构造一个带 GM 口令的请求，供各测试统一使用。
func gmAuthedReq(method, target, body string) *http.Request {
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, target, nil)
	} else {
		req = httptest.NewRequest(method, target, strings.NewReader(body))
	}
	req.Header.Set(gmTokenHeader, gmTestToken)
	return req
}

// TestGmHTTPSendWritesAudit 发放成功后要留一条审计（目标为成功 uid）。
func TestGmHTTPSendWritesAudit(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	body := `{"uids":[100003],"cType":"ZH00594","amount":2,"from":"系统","subject":"s","body":"b"}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	list := s.GM().GmAuditList(10)
	if len(list) != 1 {
		t.Fatalf("审计条数=%d want 1: %+v", len(list), list)
	}
	if list[0].Action != "send(mail)" || list[0].Target != "100003" || !list[0].OK {
		t.Fatalf("审计内容不符: %+v", list[0])
	}
	if list[0].Detail != "ZH00594×2" {
		t.Fatalf("detail=%q", list[0].Detail)
	}
}

// TestGmHTTPSendWritesAuditOnFail 发放失败也要留一条 OK=false 的审计。
func TestGmHTTPSendWritesAuditOnFail(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	body := `{"uids":[999999],"cType":"RW01001","amount":1}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	list := s.GM().GmAuditList(10)
	if len(list) != 1 || list[0].OK || list[0].Target != "999999" {
		t.Fatalf("失败审计不符: %+v", list)
	}
}

// TestGmPageHasDarkConsoleShell 页面骨架：左侧导航 / 状态条 / 工作区 / 口令遮罩 / 深色底。
func TestGmPageHasDarkConsoleShell(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, anchor := range []string{
		`id="nav"`, `id="statusbar"`, `id="view"`, `id="tokenGate"`,
		`data-page="grant"`, `data-page="browse"`, `data-page="player"`,
		`data-page="online"`, `data-page="account"`, `data-page="audit"`, `data-page="danger"`,
		`#0f1115`,
	} {
		if !strings.Contains(body, anchor) {
			t.Fatalf("页面缺锚点 %q", anchor)
		}
	}
}

// TestPlayerPageAnchors 角色页：搜索框 / 摘要卡 / 分区 tab / 内容区，
// 以及 M4 可编辑分区锚点（属性编辑 / 背包添加 / 传送 / 邮件发送）。
func TestPlayerPageAnchors(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, a := range []string{
		`id="playerSearch"`, `id="playerSummary"`, `id="playerTabs"`, `id="playerBody"`,
		// M4 可编辑分区（前端 JS 动态渲染，锚点定义在渲染函数里）。
		`id="playerAttrEdit"`, `id="playerBagAdd"`, `id="playerTeleport"`, `id="playerMailSend"`,
		`id="playerMsg"`,
		// M5 可编辑分区（宠物/技能/法宝/内丹/家园/任务）。
		`id="playerPetOps"`, `id="playerSkillOps"`, `id="playerFabaoOps"`,
		`id="playerNeidanOps"`, `id="playerHomeOps"`, `id="playerTaskOps"`,
	} {
		if !strings.Contains(body, a) {
			t.Fatalf("角色页缺锚点 %q", a)
		}
	}
}

// TestBrowsePageAnchors 浏览页：分类树 / 分页 / 总数 / 表格。
func TestBrowsePageAnchors(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, a := range []string{
		`id="browseTree"`, `id="browsePager"`, `id="browseTotal"`, `id="browseTable"`,
	} {
		if !strings.Contains(body, a) {
			t.Fatalf("浏览页缺锚点 %q", a)
		}
	}
}

// TestGrantPageAnchors 发放页：分类树 / 品质 / 列表 / 已选 / 发放按钮。
func TestGrantPageAnchors(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, a := range []string{
		`id="grantTree"`, `id="grantQuality"`, `id="grantList"`,
		`id="grantSelected"`, `id="grantSend"`, `id="grantTargets"`,
	} {
		if !strings.Contains(body, a) {
			t.Fatalf("发放页缺锚点 %q", a)
		}
	}
}

// TestGmPageV2Anchors 发放台三栏 / 账号 / 审计 / 危险操作页锚点。
func TestGmPageV2Anchors(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, a := range []string{
		// 发放台三栏与新组件：篮、方式、结果、分页。
		`id="grantBasket"`, `id="grantMode"`, `id="grantResult"`, `id="grantPager"`,
		`id="grantOnlineList"`, `id="grantGroupList"`, `id="grantFavToggle"`,
		// 账号 / 审计 / 危险操作。
		`id="accountTable"`, `id="accountSearch"`,
		`id="auditTable"`, `id="auditAction"`, `id="auditExport"`, `id="auditAuto"`,
		`id="dangerOps"`, `id="dangerSearch"`, `id="dangerTarget"`,
	} {
		if !strings.Contains(body, a) {
			t.Fatalf("V2 页面缺锚点 %q", a)
		}
	}
}

// TestGrantPageUsesFixedThreeColumnLayout 守住"发放按钮不用往下滚"这个核心不变量：
// 三栏固定视口，发放按钮在右栏（grantBasket）的固定底栏里，而不是物品长列表之后。
func TestGrantPageUsesFixedThreeColumnLayout(t *testing.T) {
	body := string(assets.GmPageHTML())
	if !strings.Contains(body, `grid-template-columns: 300px minmax(340px, 1fr) 380px`) {
		t.Fatal("发放台应使用 300 / 弹性 / 380 三栏固定布局")
	}
	if !strings.Contains(body, `#view.grant-mode { overflow: hidden;`) &&
		!strings.Contains(body, "#view.grant-mode { overflow: hidden;") {
		t.Fatal("发放台容器应锁视口高度（overflow:hidden），否则按钮又会被列表推走")
	}
	basket := strings.Index(body, `id="grantBasket"`)
	send := strings.Index(body, `id="grantSend"`)
	result := strings.Index(body, `id="grantResult"`)
	if basket < 0 || send < 0 || result < 0 || !(basket < result && result < send) {
		t.Fatal("发放按钮与结果区应位于 grantBasket 面板内（结果在按钮之前）")
	}
	// 三栏顺序必须是 目标 → 物品 → 发放篮。
	targets := strings.Index(body, `id="grantTargets"`)
	items := strings.Index(body, `id="grantList"`)
	if !(targets < items && items < basket) {
		t.Fatal("三栏顺序应为 目标 / 物品 / 发放篮")
	}
}

// TestGmHTTPItems 搜索端点：命中返回非空数组，每项含 cType/name。
func TestGmHTTPItems(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	_ = s
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodGet, "/api/items?q=%E5%AE%9D%E7%9B%92&limit=20", "")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	var resp struct {
		Items []GmItem `json:"items"`
		Total int      `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("json: %v body=%s", err, rec.Body.String())
	}
	if len(resp.Items) == 0 || resp.Total == 0 {
		t.Fatal("搜宝盒应命中")
	}
	if resp.Items[0].CType == "" || resp.Items[0].Name == "" {
		t.Fatalf("结果缺 cType/name: %+v", resp.Items[0])
	}
	if resp.Items[0].Cat == "" || resp.Items[0].Quality == "" {
		t.Fatalf("结果缺 cat/quality: %+v", resp.Items[0])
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
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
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
	req := gmAuthedReq(http.MethodGet, "/", "")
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
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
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
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("缺 cType 应 400，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}

// TestGmHTTPSendBagMode mode=bag 直发背包：钩子收到正确参数，uid 进 ok 列表。
func TestGmHTTPSendBagMode(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	var gotUID, gotAmount uint32
	var gotCType string
	s.GrantBagItemFn = func(uid uint32, cType string, amount uint32) error {
		gotUID, gotCType, gotAmount = uid, cType, amount
		return nil
	}
	body := `{"uids":[100003],"cType":"RW01001","amount":7,"mode":"bag"}`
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
			UID uint32 `json:"uid"`
		} `json:"fail"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatal(err)
	}
	if len(resp.Ok) != 1 || resp.Ok[0] != 100003 || len(resp.Fail) != 0 {
		t.Fatalf("ok 应含 100003: %+v", resp)
	}
	if gotUID != 100003 || gotCType != "RW01001" || gotAmount != 7 {
		t.Fatalf("钩子参数不符: uid=%d cType=%s amount=%d", gotUID, gotCType, gotAmount)
	}
}

// TestGmHTTPSendBagModeFail mode=bag 钩子报错（离线/背包满）→ fail 列表带原因。
func TestGmHTTPSendBagModeFail(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	s.GrantBagItemFn = func(uid uint32, cType string, amount uint32) error {
		return errBagGrantStub("角色离线，直发背包仅支持在线角色，请改用邮件")
	}
	body := `{"uids":[100004],"cType":"RW01001","amount":1,"mode":"bag"}`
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
	if len(resp.Ok) != 0 || len(resp.Fail) != 1 || resp.Fail[0].UID != 100004 || resp.Fail[0].Reason == "" {
		t.Fatalf("fail 应含 100004 及原因: %+v", resp)
	}
}

// TestGmHTTPSendBagNilHook mode=bag 但钩子未接线 → 503，邮件模式不受影响。
func TestGmHTTPSendBagNilHook(t *testing.T) {
	s, mux, dir := gmHTTPFixture(t)
	_ = s
	// GrantBagItemFn 保持 nil。
	body := `{"uids":[100003],"cType":"RW01001","amount":1,"mode":"bag"}`
	rec := httptest.NewRecorder()
	req := gmAuthedReq(http.MethodPost, "/api/send", body)
	req.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("钩子未接线应 503，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	// 不带 mode 的旧调用仍走邮件（回归）。
	const uid = uint32(100005)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "离线"}); err != nil {
		t.Fatal(err)
	}
	mailBody := `{"uids":[100005],"cType":"ZH00594","amount":1}`
	rec2 := httptest.NewRecorder()
	req2 := gmAuthedReq(http.MethodPost, "/api/send", mailBody)
	req2.Header.Set("Content-Type", "application/json")
	mux.ServeHTTP(rec2, req2)
	if rec2.Code != http.StatusOK {
		t.Fatalf("缺省 mode 邮件回归失败: status=%d body=%s", rec2.Code, rec2.Body.String())
	}
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Mailbox) != 1 {
		t.Fatalf("缺省 mode 应落盘一封邮件: %+v", st.Mailbox)
	}
}

// TestAllAPIRoutesRequireToken 表驱动守住鉴权收口：新增 /api 路由忘了包
// gmAuthWrap 时，这里必须红。查的是"没路由能绕过口令"这一个不变量。
func TestAllAPIRoutesRequireToken(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/status"},
		{http.MethodGet, "/api/categories"},
		{http.MethodGet, "/api/items?q=x"},
		{http.MethodGet, "/api/players?q=x"},
		{http.MethodGet, "/api/player?uid=1"},
		{http.MethodGet, "/api/online"},
		{http.MethodGet, "/api/mailbox?uid=1"},
		{http.MethodGet, "/api/audit?limit=10"},
		{http.MethodGet, "/api/accounts"},
		{http.MethodPost, "/api/account/password"},
		{http.MethodPost, "/api/send"},
		{http.MethodPost, "/api/player/op"},
		{http.MethodPost, "/api/player/reset"},
	}
	for _, rt := range routes {
		// 不带口令
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(rt.method, rt.path, strings.NewReader("{}")))
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 无 token 应 401，实得 %d", rt.method, rt.path, rec.Code)
		}
		// 错口令
		rec = httptest.NewRecorder()
		req := httptest.NewRequest(rt.method, rt.path, strings.NewReader("{}"))
		req.Header.Set(gmTokenHeader, "wrong-token")
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s 错 token 应 401，实得 %d", rt.method, rt.path, rec.Code)
		}
	}
}

// TestGmPlayerDetailBusyReturns503 在线角色 actor 不消费消息时，详情接口应 503 而不是卡死。
func TestGmPlayerDetailBusyReturns503(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	const uid = uint32(100003)
	// 只登记 session、不 go Run()：消息入队无人处理，GmSnapshot 必须超时。
	a := NewPlayerActor(&PlayerState{UID: uid, Name: "忙"}, nil)
	s.registerSession(uid, &session{s: s, actor: a})

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, gmAuthedReq(http.MethodGet, "/api/player?uid=100003", ""))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status=%d want 503 body=%s", rec.Code, rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "繁忙") {
		t.Fatalf("应提示角色繁忙: %s", rec.Body.String())
	}
}
