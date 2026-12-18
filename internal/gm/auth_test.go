package gm

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestVerifyToken(t *testing.T) {
	const token = "0123456789abcdef"
	cases := []struct {
		name   string
		token  string
		header string
		want   bool
	}{
		{"exact", token, token, true},
		{"trimmed", token, "  " + token + "  ", true},
		{"wrong", token, "fedcba9876543210", false},
		{"missing", token, "", false},
		{"empty expected", "", token, false},
		{"prefix", token, token[:8], false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/api/status", nil)
			if tc.header != "" {
				req.Header.Set(HeaderName, tc.header)
			}
			if got := VerifyToken(req, tc.token); got != tc.want {
				t.Fatalf("VerifyToken=%v want %v", got, tc.want)
			}
		})
	}
	if VerifyToken(nil, token) {
		t.Fatal("nil request must be rejected")
	}
}

func TestGenerateToken(t *testing.T) {
	a := GenerateToken()
	b := GenerateToken()
	if len(a) != 16 || len(b) != 16 {
		t.Fatalf("token length=%d/%d want 16", len(a), len(b))
	}
	if strings.ToLower(a) != a || strings.ToLower(b) != b {
		t.Fatalf("token must be lowercase hex: %q %q", a, b)
	}
	if a == b {
		t.Fatalf("two generated tokens should differ: %q", a)
	}
}
