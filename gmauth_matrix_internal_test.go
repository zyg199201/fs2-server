package fs2server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// TestGmWriteEndpointsRequireToken 鉴权矩阵：所有 GM 写端点在**无口令**时
// 必须一律 401，不能因为新增端点漏挂 gmAuthWrap 而敞开。逐个端点用真实 mux
// 打一遍（RegisterGmHTTP 注册的完整路由表），不带 X-GM-Token 头。
func TestGmWriteEndpointsRequireToken(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)

	// (路径, 合法的最小合法 body)——只关心鉴权，body 合法性不影响 401 判定。
	endpoints := []struct {
		path string
		body string
	}{
		{"/api/player/op", `{"uid":1,"op":"add_yuanbao","value":1}`},
		{"/api/player/bag", `{"uid":1,"op":"add","cType":"RW01001","amount":1}`},
		{"/api/player/position", `{"uid":1,"scene":1002,"x":1,"y":1}`},
		{"/api/mail", `{"uid":1,"op":"list"}`},
		{"/api/player/pet", `{"uid":1,"op":"set_level","summonId":1,"value":5}`},
		{"/api/player/skill", `{"uid":1,"op":"learn","skillId":1110101}`},
		{"/api/player/fabao", `{"uid":1,"op":"grant_all"}`},
		{"/api/player/neidan", `{"uid":1,"op":"set_xinfa_exp","value":1}`},
		{"/api/player/home", `{"uid":1,"op":"set_exp","value":1}`},
		{"/api/player/task", `{"uid":1,"op":"set_zhanmo","value":1}`},
		{"/api/player/reset", `{"uid":1,"op":"reset_newbie"}`},
		{"/api/send", `{"uids":[1],"cType":"RW01001","amount":1}`},
	}

	for _, ep := range endpoints {
		t.Run(ep.path, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, ep.path, strings.NewReader(ep.body))
			req.Header.Set("Content-Type", "application/json")
			// 故意不设 X-GM-Token。
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("无口令访问 %s 应 401，实得 %d body=%s", ep.path, rec.Code, rec.Body.String())
			}
		})
	}
}

// TestGmWriteEndpointsRejectWrongToken 口令错误也必须 401（不能只判断"有无头"）。
func TestGmWriteEndpointsRejectWrongToken(t *testing.T) {
	_, mux, _ := gmOpsFixture(t)
	req := httptest.NewRequest(http.MethodPost, "/api/player/bag",
		strings.NewReader(`{"uid":1,"op":"add","cType":"RW01001","amount":1}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(gmTokenHeader, "wrong-token")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误口令应 401，实得 %d body=%s", rec.Code, rec.Body.String())
	}
}
