package fs2server

import (
	"encoding/json"
	"fmt"
	"fs2server/internal/config"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
)

// TestGmHTTPSmokeRealListen 烟测：用 StartGmHTTP 起一个**真实监听**的 GM 控制台
// （随机端口，走 127.0.0.1 那条真路径，而非 httptest 的假 transport），
// 再用真实 HTTP client 走完 搜索 → 批量发放 → 邮箱落盘 全链路。
// 这条守卫"浏览器打开控制台、点发放、玩家收邮件"的真实网络路径。
func TestGmHTTPSmokeRealListen(t *testing.T) {
	ensureItemMetaForTest(t)
	dir := t.TempDir()
	// 预置一个离线角色存档，供发放落盘校验。
	const uid = uint32(100003)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "烟测角色"}); err != nil {
		t.Fatalf("SavePlayer: %v", err)
	}

	s := &Server{
		Cfg:     &config.ServerConfig{PlayersDir: dir, GmToken: gmTestToken},
		RpcCfg:  mailTestCfg(t),
		Players: map[uint32]*PlayerState{},
		byUID:   map[uint32]*session{},
	}

	// 起真实监听：端口 0 = 由内核分配空闲端口，避免撞真实 19810。
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer l.Close()
	go func() {
		_ = s.GM().ServeGmHTTP(l) // 阻塞服务，测试结束关 listener 即退出
	}()

	base := "http://" + l.Addr().String()

	// do 发一个带 GM 口令的真实 HTTP 请求（口令是 /api/* 的硬门槛）。
	do := func(method, path, body string) (*http.Response, error) {
		var rd io.Reader
		if body != "" {
			rd = strings.NewReader(body)
		}
		req, err := http.NewRequest(method, base+path, rd)
		if err != nil {
			return nil, err
		}
		req.Header.Set(gmTokenHeader, gmTestToken)
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		return http.DefaultClient.Do(req)
	}

	// ① 首页 HTML 可访问（页面壳不校验口令）。
	resp, err := do(http.MethodGet, "/", "")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	html, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(html), "GM") {
		t.Fatalf("首页异常: status=%d", resp.StatusCode)
	}

	// ①b 无口令访问 /api 必须 401（口令是硬门槛）。
	noTok, err := http.Get(base + "/api/items?limit=1")
	if err != nil {
		t.Fatalf("GET items 无口令: %v", err)
	}
	noTok.Body.Close()
	if noTok.StatusCode != http.StatusUnauthorized {
		t.Fatalf("无口令应 401，实得 %d", noTok.StatusCode)
	}

	// ② 搜索"宝盒"。
	resp, err = do(http.MethodGet, "/api/items?q=%E5%AE%9D%E7%9B%92&limit=20", "")
	if err != nil {
		t.Fatalf("GET items: %v", err)
	}
	var listing struct {
		Items []GmItem `json:"items"`
		Total int      `json:"total"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&listing)
	resp.Body.Close()
	if len(listing.Items) == 0 {
		t.Fatal("搜索宝盒应命中")
	}
	pick := listing.Items[0]

	// ③ 批量发放给离线角色。
	body := fmt.Sprintf(`{"uids":[%d],"cType":"%s","amount":3,"from":"系统","subject":"烟测","body":"smoke"}`, uid, pick.CType)
	resp, err = do(http.MethodPost, "/api/send", body)
	if err != nil {
		t.Fatalf("POST send: %v", err)
	}
	var sendResp struct {
		Ok   []uint32 `json:"ok"`
		Fail []struct {
			UID    uint32 `json:"uid"`
			Reason string `json:"reason"`
		} `json:"fail"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&sendResp)
	resp.Body.Close()
	if len(sendResp.Ok) != 1 || sendResp.Ok[0] != uid {
		t.Fatalf("发放应成功: %+v", sendResp)
	}

	// ④ 落盘校验：邮箱多一封带附件的邮件。
	st, err := LoadPlayer(dir, uid)
	if err != nil {
		t.Fatalf("LoadPlayer: %v", err)
	}
	if len(st.Mailbox) != 1 || len(st.Mailbox[0].Attach) != 1 || st.Mailbox[0].Attach[0].CType != pick.CType {
		t.Fatalf("烟测邮件未落盘: %+v", st.Mailbox)
	}
}
