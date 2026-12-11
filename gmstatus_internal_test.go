package fs2server

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGmStatusReportsCounts /api/status 返回在线数、存档数、监听地址与口令状态。
func TestGmStatusReportsCounts(t *testing.T) {
	s, mux, _ := gmHTTPFixture(t)
	// 造两个存档；其中一个在线。
	s.Players[100003] = &PlayerState{UID: 100003, Name: "在线甲"}
	s.Players[100004] = &PlayerState{UID: 100004, Name: "离线乙"}
	s.byUID[100003] = &session{s: s}

	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, gmAuthedReq(http.MethodGet, "/api/status", ""))
	if rr.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", rr.Code, rr.Body.String())
	}
	var st gmStatus
	if err := json.Unmarshal(rr.Body.Bytes(), &st); err != nil {
		t.Fatalf("json: %v", err)
	}
	if st.Players != 2 {
		t.Fatalf("players=%d want 2", st.Players)
	}
	if st.Online != 1 {
		t.Fatalf("online=%d want 1", st.Online)
	}
	if st.Addr == "" {
		t.Fatal("addr 不应为空（缺配置时用默认值兜底）")
	}
	if !st.TokenOn {
		t.Fatal("fixture 配了口令，tokenOn 应为 true")
	}
}

// TestGmStatusRequiresToken /api/status 同样要口令。
func TestGmStatusRequiresToken(t *testing.T) {
	_, mux, _ := gmHTTPFixture(t)
	rr := httptest.NewRecorder()
	mux.ServeHTTP(rr, httptest.NewRequest(http.MethodGet, "/api/status", nil))
	if rr.Code != http.StatusUnauthorized {
		t.Fatalf("status=%d want 401", rr.Code)
	}
}
