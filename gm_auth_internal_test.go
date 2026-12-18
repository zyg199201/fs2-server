package fs2server

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"testing"
)

// TestGmCheckTokenRejectsMissingAndWrong 口令校验：缺头/值错一律拒，前后空白要 trim，
// 服务端口令为空时一律拒（未配置=不通，由启动流程保证运行期非空）。
func TestGmCheckTokenRejectsMissingAndWrong(t *testing.T) {
	s := &Server{}
	cases := []struct {
		header string
		want   string
		ok     bool
	}{
		{"", "abc123", false},          // 没带头
		{"wrong", "abc123", false},     // 值错
		{"  abc123  ", "abc123", true}, // 前后空白 trim 后放行
		{"abc123", "", false},          // 服务端口令为空，一律拒
	}
	for _, c := range cases {
		r := httptest.NewRequest(http.MethodGet, "/api/items", nil)
		if c.header != "" {
			r.Header.Set(gmTokenHeader, c.header)
		}
		if got := s.GM().GmCheckToken(r, c.want); got != c.ok {
			t.Fatalf("header=%q want=%q got=%v want %v", c.header, c.want, got, c.ok)
		}
	}
}

// TestGenerateGmTokenIs16Hex 生成的口令是 16 位小写 hex，且两次不同。
func TestGenerateGmTokenIs16Hex(t *testing.T) {
	tok := GenerateGmToken()
	if len(tok) != 16 {
		t.Fatalf("len=%d want 16", len(tok))
	}
	if _, err := hex.DecodeString(tok); err != nil {
		t.Fatalf("非 hex: %v", err)
	}
	if tok == GenerateGmToken() {
		t.Fatal("两次生成相同，随机源有问题")
	}
}
