package probe

import (
	"testing"

	"github.com/nhtakb53/unkongnown/internal/browser"
)

// 캡처를 만든 브라우저 버전 읽기.
//
// 이 값 하나로 골든이 낡았는지를 판단합니다. 여기서 0이 나오면 "모른다"가
// 되어 낡음 경고가 조용히 사라지므로, 못 읽는 경우를 정확히 알아야 합니다.

func TestBrowserMajorPrefersRecordedVersion(t *testing.T) {
	c := &Capture{
		Browser: &browser.Version{Major: 151, Full: "151.0.7922.138"},
		HTTP:    &HTTP{UserAgent: "Chrome/999.0.0.0 Safari/537.36"},
	}
	// UA는 major만 싣고 나머지를 0으로 뭉갭니다. 기록된 값이 있으면
	// 그쪽이 더 정확합니다.
	if got := c.BrowserMajor(); got != 151 {
		t.Errorf("기록된 버전을 안 씁니다: %d", got)
	}
}

func TestBrowserMajorFallsBackToUA(t *testing.T) {
	// 저장소의 골든 넷 중 셋에는 browser 필드가 없습니다. 그것들이
	// 검사에서 빠지지 않으려면 UA로 물러설 수 있어야 합니다.
	c := &Capture{HTTP: &HTTP{
		UserAgent: "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
			"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36",
	}}
	if got := c.BrowserMajor(); got != 151 {
		t.Errorf("UA에서 못 뽑았습니다: %d", got)
	}
}

func TestBrowserMajorFallsBackWhenVersionEmpty(t *testing.T) {
	// Browser 필드가 있어도 안이 비었으면 UA를 봐야 합니다.
	c := &Capture{
		Browser: &browser.Version{},
		HTTP:    &HTTP{UserAgent: "Chrome/151.0.0.0 Safari/537.36"},
	}
	if got := c.BrowserMajor(); got != 151 {
		t.Errorf("빈 Browser 필드에서 멈췄습니다: %d", got)
	}
}

func TestMajorFromUA(t *testing.T) {
	cases := []struct {
		name string
		ua   string
		want int
	}{
		{"진짜 Chrome", "Mozilla/5.0 (Macintosh) Chrome/151.0.0.0 Safari/537.36", 151},
		{"버전이 끝", "Chrome/151", 151},
		{"패치까지", "Chrome/151.0.7922.138", 151},
		{"뒤에 공백", "Chrome/152 Safari/537.36", 152},
		{"Chrome 아님", "Go-http-client/2.0", 0},
		{"빈 문자열", "", 0},
		{"버전 없음", "Chrome/", 0},
		{"숫자 아님", "Chrome/abc.0", 0},
		{"점으로 시작", "Chrome/.151", 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := majorFromUA(tc.ua); got != tc.want {
				t.Errorf("majorFromUA(%q) = %d, want %d", tc.ua, got, tc.want)
			}
		})
	}
}

func TestBrowserMajorUnknown(t *testing.T) {
	cases := []struct {
		name string
		c    *Capture
	}{
		{"nil 캡처", nil},
		{"HTTP 없음", &Capture{}},
		{"브라우저가 아님", &Capture{HTTP: &HTTP{UserAgent: "Go-http-client/2.0"}}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.c.BrowserMajor(); got != 0 {
				t.Errorf("모르는 경우인데 %d가 나옵니다", got)
			}
		})
	}
}
