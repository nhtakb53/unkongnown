package engine

import (
	"errors"
	"strings"
	"sync"
	"testing"
)

// 네트워크 가로채기.
//
// 가장 중요한 성질은 "어떤 요청도 멈춘 채 남지 않는다"입니다.
// 하나라도 놓치면 페이지가 그 자리에서 굳습니다.

func TestMatchPattern(t *testing.T) {
	tests := []struct {
		pattern, url string
		want         bool
	}{
		{"*", "https://a.com/x", true},
		{"", "https://a.com/x", true},
		{"https://a.com/x", "https://a.com/x", true},
		{"https://a.com/x", "https://a.com/y", false},
		{"*/api/*", "https://a.com/api/me", true},
		{"*/api/*", "https://a.com/v1/me", false},
		{"*/api/me", "https://a.com/api/me", true},
		{"*/api/me", "https://a.com/api/men", false},
		{"https://a.com/*", "https://a.com/deep/path", true},
		{"https://a.com/*", "https://b.com/deep/path", false},
		{"*.png", "https://a.com/x/y.png", true},
		{"*.png", "https://a.com/x/y.jpg", false},
		{"*/a/*/b/*", "https://x.com/a/mid/b/end", true},
		{"*/a/*/b/*", "https://x.com/a/mid/c/end", false},
	}
	for _, tt := range tests {
		if got := matchPattern(tt.pattern, tt.url); got != tt.want {
			t.Errorf("matchPattern(%q, %q) = %v, want %v",
				tt.pattern, tt.url, got, tt.want)
		}
	}
}

// TestRouteDoesNotStallPage는 가로채기를 켜도 페이지가 정상 동작하는지
// 확인합니다. 매칭되지 않는 요청을 통과시키지 않으면 여기서 굳습니다.
func TestRouteDoesNotStallPage(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*/절대없는경로/*", func(r *Route) error {
		return r.Abort("")
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}

	// 어디에도 안 맞는 라우트만 걸었으므로 페이지는 평소대로 떠야 합니다.
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v — 가로채기가 요청을 멈춰 세운 것으로 보임", err)
	}
	if title, _ := s.Title(ctx); title != "unkongnown fixture" {
		t.Errorf("title = %q", title)
	}
}

func TestRouteFulfillReplacesResponse(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*/api/me", func(r *Route) error {
		return r.Fulfill(200, "application/json", []byte(`{"from":"mock"}`))
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if err := s.Click(ctx, "#callapi"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if err := s.WaitForText(ctx, "#api-result", "mock"); err != nil {
		got, _ := s.Text(ctx, "#api-result")
		t.Fatalf("응답이 바뀌지 않음: %q (%v)", got, err)
	}
}

func TestRouteAbortFailsRequest(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*/api/me", func(r *Route) error {
		return r.Abort("")
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.Click(ctx, "#callapi"); err != nil {
		t.Fatalf("Click: %v", err)
	}

	// 페이지의 fetch가 실패해야 합니다.
	if err := s.WaitForText(ctx, "#api-result", "실패"); err != nil {
		got, _ := s.Text(ctx, "#api-result")
		t.Errorf("차단되지 않음: %q", got)
	}
}

// TestRouteSeesRequestDetails는 핸들러가 요청 내용을 볼 수 있는지
// 확인합니다. 어떤 요청이 나갔는지 검증하는 용도입니다.
func TestRouteSeesRequestDetails(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	var mu sync.Mutex
	var seen []string

	if err := s.Route(ctx, "*/api/*", func(r *Route) error {
		mu.Lock()
		seen = append(seen, r.Request.Method+" "+r.Request.URL)
		mu.Unlock()
		return r.Continue()
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.Click(ctx, "#callapi"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if err := s.WaitForText(ctx, "#api-result", "server"); err != nil {
		t.Fatalf("실제 서버 응답이 오지 않음: %v", err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 1 {
		t.Fatalf("관측한 요청 %d건: %v", len(seen), seen)
	}
	if !strings.HasPrefix(seen[0], "GET ") || !strings.Contains(seen[0], "/api/me") {
		t.Errorf("요청 내용이 틀림: %q", seen[0])
	}
}

// TestRouteFirstMatchWins는 먼저 등록한 라우트가 이기는지 확인합니다.
func TestRouteFirstMatchWins(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*/api/me", func(r *Route) error {
		return r.Fulfill(200, "text/plain", []byte("첫째"))
	}); err != nil {
		t.Fatalf("Route 1: %v", err)
	}
	if err := s.Route(ctx, "*/api/*", func(r *Route) error {
		return r.Fulfill(200, "text/plain", []byte("둘째"))
	}); err != nil {
		t.Fatalf("Route 2: %v", err)
	}

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.Click(ctx, "#callapi"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	if err := s.WaitForText(ctx, "#api-result", "첫째"); err != nil {
		got, _ := s.Text(ctx, "#api-result")
		t.Errorf("#api-result = %q, want 첫째", got)
	}
}

// TestRouteHandlerErrorDoesNotStall은 핸들러가 실패해도 요청이 멈춘 채
// 남지 않는지 확인합니다. 페이지가 굳는 것이 최악입니다.
func TestRouteHandlerErrorDoesNotStall(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*", func(r *Route) error {
		return errors.New("의도된 핸들러 실패")
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v — 핸들러 실패가 페이지를 멈춤", err)
	}
	if title, _ := s.Title(ctx); title != "unkongnown fixture" {
		t.Errorf("title = %q", title)
	}
}

func TestUnrouteStopsIntercepting(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Route(ctx, "*/api/me", func(r *Route) error {
		return r.Fulfill(200, "text/plain", []byte("mock"))
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}
	if err := s.Unroute(ctx); err != nil {
		t.Fatalf("Unroute: %v", err)
	}

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.Click(ctx, "#callapi"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	// 가로채기를 껐으므로 실제 서버 응답이 와야 합니다.
	if err := s.WaitForText(ctx, "#api-result", "server"); err != nil {
		got, _ := s.Text(ctx, "#api-result")
		t.Errorf("#api-result = %q, want 실제 서버 응답", got)
	}
}

func TestRouteRejectsNilHandler(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Route(ctx, "*", nil); err == nil {
		t.Error("nil 핸들러인데 오류가 없음")
	}
}
