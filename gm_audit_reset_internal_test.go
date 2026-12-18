package fs2server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGmUnauthorizedAccessWritesAudit 无口令/错口令访问 GM API：401 且写失败审计。
func TestGmUnauthorizedAccessWritesAudit(t *testing.T) {
	s, mux, _ := gmOpsFixture(t)
	for _, tc := range []struct {
		name   string
		token  string
		method string
		path   string
	}{
		{"no_token_read", "", http.MethodGet, "/api/status"},
		{"wrong_token_write", "wrong-token", http.MethodPost, "/api/player/op"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(tc.method, tc.path, nil)
			if tc.token != "" {
				req.Header.Set(gmTokenHeader, tc.token)
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)
			if rec.Code != http.StatusUnauthorized {
				t.Fatalf("应 401，实得 %d body=%s", rec.Code, rec.Body.String())
			}
			list := s.GM().GmAuditList(10)
			if len(list) == 0 {
				t.Fatal("未授权访问必须写审计")
			}
			e := list[0]
			if e.Action != "auth_denied" || e.OK || e.Target == "" || e.Detail != tc.method+" "+tc.path {
				t.Fatalf("未授权审计条目不符: %+v", e)
			}
		})
	}
}

// P4 第十三批：/api/player/reset 是历史遗留的直写路径，补齐成功与失败审计。

func TestGmOpsResetWritesAuditOnSuccess(t *testing.T) {
	const uid = uint32(100208)
	s, mux, dir := gmOpsFixture(t)
	if err := SavePlayer(dir, uid, &PlayerState{UID: uid, Name: "审计重置", QuestState: QuestState{NewbieStage: 5}, SceneState: SceneState{SceneID: 1003}}); err != nil {
		t.Fatal(err)
	}
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100208,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
	}
	list := s.GM().GmAuditList(10)
	if len(list) == 0 {
		t.Fatal("重置成功必须写审计")
	}
	e := list[0]
	if e.Action != "reset_newbie" || e.Target != "100208" || !e.OK {
		t.Fatalf("审计条目不符: %+v", e)
	}
}

func TestGmOpsResetWritesAuditOnFailure(t *testing.T) {
	const uid = uint32(100209)
	s, mux, _ := gmOpsOnlineFixture(t, uid, &PlayerState{UID: uid, Name: "在线重置"})
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100209,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusConflict {
		t.Fatalf("应 409，实得 %d body=%s", rec.Code, rec.Body.String())
	}
	list := s.GM().GmAuditList(10)
	if len(list) == 0 {
		t.Fatal("在线拒绝的重置尝试也必须写审计")
	}
	e := list[0]
	if e.Action != "reset_newbie" || e.Target != "100209" || e.OK {
		t.Fatalf("审计条目不符: %+v", e)
	}
}

func TestGmOpsResetWritesAuditOnMissing(t *testing.T) {
	s, mux, _ := gmOpsFixture(t)
	rec := gmOpsPost(t, mux, "/api/player/reset", `{"uid":100210,"op":"reset_newbie"}`, true)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("应 404，实得 %d", rec.Code)
	}
	list := s.GM().GmAuditList(10)
	if len(list) == 0 || list[0].Action != "reset_newbie" || list[0].Target != "100210" || list[0].OK {
		t.Fatalf("不存在角色的重置尝试也必须写失败审计: %+v", list)
	}
}
