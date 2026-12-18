package fs2server

// gm_online_internal_test.go —— 在线玩家列表断言。
//
// 本列表只读标量字段（uid/名字/等级/场景/HP/战斗状态），不走 actor 快照：
// 3 秒刷新一次的列表若每个角色都投消息，会把 actor 队列压满。

import (
	"encoding/json"
	"fs2server/internal/assets"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGmOnlineListsOnlyOnlinePlayers 只返回在线角色，按 uid 升序。
func TestGmOnlineListsOnlyOnlinePlayers(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	s.Players[100004] = &PlayerState{UID: 100004, Name: "离线乙", Level: 5}
	s.Players[100003] = &PlayerState{UID: 100003, Name: "在线甲", Level: 10, SceneState: SceneState{SceneID: 1001}, HP: 50, HPMax: 100}
	s.byUID[100003] = &session{s: s}

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/online", ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var list []GmOnlinePlayer
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil {
		t.Fatalf("json: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("只应返回在线角色，实得 %d: %+v", len(list), list)
	}
	if list[0].UID != 100003 || list[0].Name != "在线甲" || list[0].Level != 10 || list[0].Scene != 1001 {
		t.Fatalf("字段不符: %+v", list[0])
	}
}

// TestGmOnlineEmpty 无人在线时返回空数组（不是 null，前端好处理）。
func TestGmOnlineEmpty(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/online", ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d", rr.Code)
	}
	if body := strings.TrimSpace(rr.Body.String()); body != "[]" {
		t.Fatalf("空列表应返回 []，实得 %q", body)
	}
}

// TestOnlinePageAnchors 在线页锚点。
func TestOnlinePageAnchors(t *testing.T) {
	body := string(assets.GmPageHTML())
	for _, a := range []string{`id="onlineTable"`, `id="onlineRefresh"`} {
		if !strings.Contains(body, a) {
			t.Fatalf("在线页缺锚点 %q", a)
		}
	}
}
