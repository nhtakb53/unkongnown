package jsprobe

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestPageEmbedsToken(t *testing.T) {
	page, err := Page("deadbeef")
	if err != nil {
		t.Fatalf("Page: %v", err)
	}
	if strings.Contains(page, configPlaceholder) {
		t.Error("자리표시자가 치환되지 않음")
	}
	// 설정 JSON에 필드가 늘 수 있으므로 토큰 항목만 봅니다.
	if !strings.Contains(page, `"token":"deadbeef"`) {
		t.Error("토큰이 페이지에 박히지 않음")
	}
	// 페이지가 실제 프로브를 담고 있는지 최소한으로 확인합니다.
	for _, must := range []string{"cdp.proto_proxy_trap", "cdp.error_stack_getter", "cdp.prepare_stack_trace", "/collect"} {
		if !strings.Contains(page, must) {
			t.Errorf("페이지에 %q가 없음", must)
		}
	}
}

// TestPageWithOptionsCarriesFlags는 설정이 페이지로 전달되는지 봅니다.
func TestPageWithOptionsCarriesFlags(t *testing.T) {
	off, err := PageWith("aa", Options{})
	if err != nil {
		t.Fatalf("PageWith: %v", err)
	}
	if !strings.Contains(off, `"webrtc":false`) {
		t.Error("기본값에서 webrtc가 꺼져 있지 않음")
	}

	on, err := PageWith("aa", Options{WebRTC: true})
	if err != nil {
		t.Fatalf("PageWith: %v", err)
	}
	if !strings.Contains(on, `"webrtc":true`) {
		t.Error("WebRTC 설정이 전달되지 않음")
	}
}

func TestNewTokenIsRandom(t *testing.T) {
	seen := make(map[string]bool)
	for range 16 {
		tok, err := NewToken()
		if err != nil {
			t.Fatalf("NewToken: %v", err)
		}
		if len(tok) != 32 {
			t.Errorf("토큰 길이 = %d, want 32", len(tok))
		}
		if seen[tok] {
			t.Fatalf("토큰이 중복됨: %s", tok)
		}
		seen[tok] = true
	}
}

func TestCanonical(t *testing.T) {
	tests := []struct {
		in   any
		want string
	}{
		{nil, "null"},
		{"hello", "hello"},
		{true, "true"},
		{false, "false"},
		{float64(10), "10"},
		{float64(1.5), "1.5"},
		{[]any{}, "[]"},
		{[]any{"a", "b"}, "[a, b]"},
		{[]any{float64(1), true, nil}, "[1, true, null]"},
	}
	for _, tt := range tests {
		if got := Canonical(tt.in); got != tt.want {
			t.Errorf("Canonical(%#v) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

// TestCanonicalSurvivesJSONRoundTrip은 저장 후 다시 읽어도 같은 문자열이
// 나오는지 확인합니다. 아니면 골든과 비교할 때마다 거짓 불일치가 납니다.
func TestCanonicalSurvivesJSONRoundTrip(t *testing.T) {
	orig := &Result{Probes: map[string]any{
		"a.bool":   true,
		"a.int":    10,
		"a.string": "x",
		"a.list":   []string{"p", "q"},
		"a.null":   nil,
	}}

	b, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	var back Result
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	want := map[string]string{
		"a.bool":   "true",
		"a.int":    "10",
		"a.string": "x",
		"a.list":   "[p, q]",
		"a.null":   "null",
	}
	for k, w := range want {
		if got := back.Value(k); got != w {
			t.Errorf("왕복 후 %s = %q, want %q", k, got, w)
		}
	}
}

func TestResultValueMissingKey(t *testing.T) {
	r := &Result{Probes: map[string]any{"a": 1}}
	if got := r.Value("nope"); got != "" {
		t.Errorf("없는 키 = %q, want 빈 문자열", got)
	}
}

func TestResultKeysSorted(t *testing.T) {
	r := &Result{Probes: map[string]any{"c": 1, "a": 2, "b": 3}}
	got := strings.Join(r.Keys(), ",")
	if got != "a,b,c" {
		t.Errorf("Keys() = %q, want a,b,c", got)
	}
}

func TestNilResultIsSafe(t *testing.T) {
	var r *Result
	if r.Keys() != nil {
		t.Error("nil Result의 Keys는 nil이어야 함")
	}
	if r.Value("x") != "" {
		t.Error("nil Result의 Value는 빈 문자열이어야 함")
	}
}
