package navretry

import (
	"errors"
	"testing"
)

// 다시 걸기 규칙. 브라우저 없이 돕니다.
//
// 이 그물이 너무 넓으면 진짜 회귀를 삼키고, 너무 좁으면 원래 문제가
// 그대로 남습니다.

func TestIsTransient(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"net::ERR_CONNECTION_CLOSED", true},
		{"net::ERR_CONNECTION_RESET", true},
		{"net::ERR_EMPTY_RESPONSE", true},
		{"net::ERR_SOCKET_NOT_CONNECTED", true},

		// 서버가 안 떠 있다는 뜻입니다. 우리가 띄운 서버가 그렇다면
		// 진짜 결함이므로 다시 걸면 안 됩니다.
		{"net::ERR_CONNECTION_REFUSED", false},

		{"net::ERR_CERT_AUTHORITY_INVALID", false},
		{"net::ERR_NAME_NOT_RESOLVED", false},
		{"net::ERR_ABORTED", false},
		{"net::ERR_FAILED", false},
		{"", false},
	}
	for _, tc := range cases {
		if got := IsTransient(tc.text); got != tc.want {
			t.Errorf("IsTransient(%q) = %v, want %v", tc.text, got, tc.want)
		}
	}
}

func TestDoCallsOnceWhenItWorks(t *testing.T) {
	calls, notes := 0, 0
	err := Do(
		func() error { calls++; return nil },
		func(error) { notes++ },
	)
	if err != nil || calls != 1 || notes != 0 {
		t.Errorf("err=%v calls=%d notes=%d — 한 번만 걸고 조용해야 합니다", err, calls, notes)
	}
}

func TestDoTriesAgainAndSaysSo(t *testing.T) {
	calls, notes := 0, 0
	err := Do(
		func() error {
			calls++
			if calls == 1 {
				return errors.New("engine: 이동 실패: net::ERR_CONNECTION_CLOSED")
			}
			return nil
		},
		func(error) { notes++ },
	)
	if err != nil {
		t.Errorf("두 번째에 됐는데 오류: %v", err)
	}
	if calls != 2 {
		t.Errorf("%d번 걸었습니다 — 한 번 더 걸어야 합니다", calls)
	}
	if notes != 1 {
		t.Errorf("다시 걸었다는 사실을 안 남겼습니다 (notes=%d)", notes)
	}
}

func TestDoDoesNotRetryRealFailures(t *testing.T) {
	calls, notes := 0, 0
	want := errors.New("engine: 이동 실패: net::ERR_CONNECTION_REFUSED")
	err := Do(
		func() error { calls++; return want },
		func(error) { notes++ },
	)
	if !errors.Is(err, want) {
		t.Errorf("오류를 그대로 안 돌려줍니다: %v", err)
	}
	if calls != 1 || notes != 0 {
		t.Errorf("calls=%d notes=%d — 진짜 실패는 한 번만 걸어야 합니다", calls, notes)
	}
}

func TestDoGivesUpAfterTwo(t *testing.T) {
	// 두 번 연속이면 기계 사정이 아닙니다. 무한정 걸면 실패를 영영
	// 안 알리게 됩니다.
	calls := 0
	err := Do(
		func() error {
			calls++
			return errors.New("engine: 이동 실패: net::ERR_CONNECTION_CLOSED")
		},
		func(error) {},
	)
	if err == nil {
		t.Fatal("두 번 다 실패했는데 성공이라고 합니다")
	}
	if calls != 2 {
		t.Errorf("%d번 걸었습니다 — 두 번에서 멈춰야 합니다", calls)
	}
}
