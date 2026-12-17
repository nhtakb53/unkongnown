package session_test

import "testing"

// 판정 규칙만 따로 봅니다. 브라우저가 필요 없습니다.
//
// 이 규칙이 틀리면 잡음을 결함으로 올리거나, 진짜 증거를 놓칩니다.
// 실제로 한 판만 보고 판정하다가 리눅스 러너에서 잡음을 실패로 올렸습니다.

func TestJudgePreconnect(t *testing.T) {
	cases := []struct {
		name   string
		rounds []preconnectRound
		want   preconnectVerdict
	}{
		{
			"한 판이라도 둘 다 늘면 확인",
			[]preconnectRound{{1, 1, 1}, {1, 2, 2}},
			preconnectConfirmed,
		},
		{
			"아무 판도 안 늘면 Chrome이 건너뛴 것",
			[]preconnectRound{{1, 1, 1}, {2, 2, 2}, {1, 1, 1}},
			preconnectSkipped,
		},
		{
			"러너에서 실제로 나온 세 판 — 갈리는 중",
			[]preconnectRound{{1, 1, 2}, {1, 1, 1}, {1, 2, 1}},
			preconnectNoisy,
		},
		{
			"마우스만 꾸준히 늘면 원인이 hover가 아님",
			[]preconnectRound{{1, 2, 1}, {1, 2, 1}, {1, 1, 1}},
			preconnectContradictory,
		},
		{
			"마우스가 한 판만 늘면 아직 증거가 아님",
			[]preconnectRound{{1, 2, 1}, {1, 1, 1}, {1, 1, 1}},
			preconnectNoisy,
		},
		{
			"hover만 늘어도 단정하지 않음",
			[]preconnectRound{{1, 1, 2}, {1, 1, 2}, {1, 1, 1}},
			preconnectNoisy,
		},
		{"판이 없으면 건너뛴 것", nil, preconnectSkipped},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := judgePreconnect(tc.rounds); got != tc.want {
				t.Errorf("judgePreconnect(%v) = %v, want %v", tc.rounds, got, tc.want)
			}
		})
	}
}

func TestPreconnectRoundConfirmsNeedsBoth(t *testing.T) {
	// 마우스만, 또는 hover만 늘어난 것은 확인이 아닙니다. 둘 다 늘어야
	// "hover가 원인"이라고 말할 수 있습니다.
	cases := []struct {
		r    preconnectRound
		want bool
	}{
		{preconnectRound{1, 2, 2}, true},
		{preconnectRound{1, 2, 1}, false},
		{preconnectRound{1, 1, 2}, false},
		{preconnectRound{1, 1, 1}, false},
	}
	for _, tc := range cases {
		if got := tc.r.confirms(); got != tc.want {
			t.Errorf("%v.confirms() = %v, want %v", tc.r, got, tc.want)
		}
	}
}
