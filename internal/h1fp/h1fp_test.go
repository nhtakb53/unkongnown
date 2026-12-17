package h1fp

import (
	"strings"
	"testing"
)

func req(lines ...string) []byte {
	return []byte(strings.Join(lines, "\r\n") + "\r\n\r\n")
}

func TestParseKeepsOrderAndCasing(t *testing.T) {
	fp, err := Parse(req(
		"GET /ticket HTTP/1.1",
		"Host: example.com",
		"Connection: keep-alive",
		"User-Agent: Chrome",
		"Accept-Encoding: gzip",
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if fp.Method != "GET" || fp.Path != "/ticket" || fp.Version != "HTTP/1.1" {
		t.Errorf("요청 줄 = %+v", fp)
	}
	want := "Host,Connection,User-Agent,Accept-Encoding"
	if got := strings.Join(fp.HeaderOrder, ","); got != want {
		t.Errorf("순서 = %q, want %q", got, want)
	}
	if fp.Fingerprint != "GET|HTTP/1.1|"+want {
		t.Errorf("요약 = %q", fp.Fingerprint)
	}
}

// TestParsePreservesExactCasing은 대소문자를 그대로 두는지 봅니다.
// h1에서는 그것 자체가 지문입니다 — h2는 소문자로 강제되어 이 축이 없습니다.
func TestParsePreservesExactCasing(t *testing.T) {
	fp, err := Parse(req(
		"GET / HTTP/1.1",
		"host: example.com",
		"user-agent: curl",
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(fp.HeaderOrder, ","); got != "host,user-agent" {
		t.Errorf("대소문자가 바뀜: %q", got)
	}
	if fp.CasingOf() != "소문자" {
		t.Errorf("관례 = %q, want 소문자", fp.CasingOf())
	}
}

func TestCasingOf(t *testing.T) {
	tests := []struct {
		headers []string
		want    string
	}{
		{[]string{"Host", "User-Agent"}, "표준형"},
		{[]string{"host", "user-agent"}, "소문자"},
		{[]string{"Host", "user-agent"}, "섞임"},
		{[]string{"HOST", "User-Agent"}, "제각각"},
		{nil, "(없음)"},
	}
	for _, tt := range tests {
		fp := &Fingerprint{HeaderOrder: tt.headers}
		if got := fp.CasingOf(); got != tt.want {
			t.Errorf("CasingOf(%v) = %q, want %q", tt.headers, got, tt.want)
		}
	}
}

// TestParseIgnoresContinuationLines는 이어지는 줄을 새 헤더로 세지
// 않는지 봅니다. 세면 순서가 틀어집니다.
func TestParseIgnoresContinuationLines(t *testing.T) {
	fp, err := Parse(req(
		"GET / HTTP/1.1",
		"Host: example.com",
		"X-Long: 첫줄",
		"  이어지는줄",
		"Accept: */*",
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := "Host,X-Long,Accept"
	if got := strings.Join(fp.HeaderOrder, ","); got != want {
		t.Errorf("순서 = %q, want %q", got, want)
	}
}

// TestParseNeedsCompleteHeaders는 덜 온 요청을 조용히 받아들이지
// 않는지 봅니다. 받아들이면 잘린 순서를 지문이라고 내놓게 됩니다.
func TestParseNeedsCompleteHeaders(t *testing.T) {
	partial := []byte("GET / HTTP/1.1\r\nHost: example.com\r\nUser-Ag")
	if _, err := Parse(partial); err == nil {
		t.Error("덜 온 요청인데 통과함")
	}
	if _, err := Parse(nil); err == nil {
		t.Error("빈 입력인데 통과함")
	}
}

// TestParseAcceptsLFOnly는 \n만 쓰는 클라이언트도 읽는지 봅니다.
// 재려는 것은 형식 준수가 아니라 순서입니다.
func TestParseAcceptsLFOnly(t *testing.T) {
	fp, err := Parse([]byte("GET / HTTP/1.1\nHost: a\nAccept: b\n\n"))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(fp.HeaderOrder, ","); got != "Host,Accept" {
		t.Errorf("순서 = %q", got)
	}
}

func TestParseRejectsBadRequestLine(t *testing.T) {
	if _, err := Parse([]byte("이상함\r\nHost: a\r\n\r\n")); err == nil {
		t.Error("요청 줄이 이상한데 통과함")
	}
}

func TestLowerOrder(t *testing.T) {
	fp := &Fingerprint{HeaderOrder: []string{"Host", "User-Agent"}}
	if got := strings.Join(fp.LowerOrder(), ","); got != "host,user-agent" {
		t.Errorf("LowerOrder = %q", got)
	}
	// 원본을 건드리면 안 됩니다.
	if fp.HeaderOrder[0] != "Host" {
		t.Error("원본이 바뀜")
	}
}
