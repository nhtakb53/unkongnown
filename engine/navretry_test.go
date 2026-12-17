package engine

import (
	"strings"
	"sync/atomic"
	"testing"
)

// 이동 재시도.
//
// Chrome이 뜬 직후 인증서 검증기 설정이 갱신되면 진행 중이던 이동이
// ERR_CERT_VERIFIER_CHANGED로 버려집니다. 다시 걸라는 뜻이지 실패가
// 아닙니다. 리눅스 러너에서 기동 1~2초 안의 첫 이동이 그렇게 죽었습니다.
//
// 그 오류는 우리가 마음대로 일으킬 수 없어서, 재시도 경로를 재려면
// 판정 함수를 바꿔 끼워 다른 오류를 재시도 대상으로 만듭니다.

func TestNavigateRetriesRetryableError(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	swapRetryable(t, "ERR_BLOCKED_BY_CLIENT")

	var tries atomic.Int32
	if err := s.Route(ctx, "*", func(r *Route) error {
		// 첫 번째만 버립니다. 두 번째는 통과시킵니다.
		if tries.Add(1) == 1 {
			return r.Abort("BlockedByClient")
		}
		return r.Continue()
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("재시도로 성공했어야 합니다: %v", err)
	}
	if n := tries.Load(); n < 2 {
		t.Errorf("요청이 %d번만 나갔습니다 — 다시 걸지 않았습니다", n)
	}
}

func TestNavigateDoesNotRetryOtherErrors(t *testing.T) {
	// 진짜 실패까지 다시 걸면 시간만 버리고, 실패를 늦게 알립니다.
	s, ctx := newSession(t)
	url := newFixture(t)

	swapRetryable(t, "ERR_CERT_VERIFIER_CHANGED") // 기본값 그대로

	var tries atomic.Int32
	if err := s.Route(ctx, "*", func(r *Route) error {
		tries.Add(1)
		return r.Abort("BlockedByClient")
	}); err != nil {
		t.Fatalf("Route: %v", err)
	}

	if err := s.Navigate(ctx, url); err == nil {
		t.Fatal("막힌 요청인데 이동이 성공함")
	}
	if n := tries.Load(); n != 1 {
		t.Errorf("재시도 대상이 아닌데 %d번 걸었습니다", n)
	}
}

func TestRetryableNavErrorPicksOnlyTheVerifierError(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"net::ERR_CERT_VERIFIER_CHANGED", true},
		{"net::ERR_CERT_AUTHORITY_INVALID", false},
		{"net::ERR_CERT_DATE_INVALID", false},
		{"net::ERR_CONNECTION_REFUSED", false},
		{"net::ERR_ABORTED", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := isRetryableNavError(tc.text); got != tc.want {
			t.Errorf("isRetryableNavError(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

// swapRetryable은 재시도 판정을 시험 동안만 바꿉니다.
func swapRetryable(t *testing.T, marker string) {
	t.Helper()
	old := isRetryableNavError
	isRetryableNavError = func(text string) bool { return strings.Contains(text, marker) }
	t.Cleanup(func() { isRetryableNavError = old })
}
