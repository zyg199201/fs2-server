package fs2server

import (
	"encoding/json"
	"fmt"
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
		Cfg:     &ServerConfig{PlayersDir: dir},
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
		_ = s.ServeGmHTTP(l) // 阻塞服务，测试结束关 listener 即退出
	}()

	base := "http://" + l.Addr().String()

	// ① 首页 HTML 可访问。
	resp, err := http.Get(base + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	html, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != 200 || !strings.Contains(string(html), "GM") {
		t.Fatalf("首页异常: status=%d", resp.StatusCode)
	}

	// ② 搜索"宝盒"。
	resp, err = http.Get(base + "/api/items?q=%E5%AE%9D%E7%9B%92&limit=20")
	if err != nil {
		t.Fatalf("GET items: %v", err)
	}
	var items []GmItem
	_ = json.NewDecoder(resp.Body).Decode(&items)
	resp.Body.Close()
	if len(items) == 0 {
		t.Fatal("搜索宝盒应命中")
	}
	pick := items[0]

	// ③ 批量发放给离线角色。
	body := fmt.Sprintf(`{"uids":[%d],"cType":"%s","amount":3,"from":"系统","subject":"烟测","body":"smoke"}`, uid, pick.CType)
	resp, err = http.Post(base+"/api/send", "application/json", strings.NewReader(body))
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
