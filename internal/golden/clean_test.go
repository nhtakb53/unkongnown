package golden

import (
	"path/filepath"
	"strings"
	"testing"
)

// 커밋된 Chrome 골든이 오염되지 않았는지 봅니다.
//
// # 왜 필요한가
//
// 골든은 모든 비교의 기준입니다. 여기가 틀리면 그 위의 모든 판정이
// 조용히 틀립니다 — 그리고 틀렸다는 것을 알려줄 것이 없습니다.
//
// 오염되는 길이 둘 있습니다.
//
//	자동화로 뜸        기준선에 자동화 흔적이 박힙니다. 그때부터
//	                  navigator.webdriver=true가 "정상"이 됩니다.
//	경고를 통과하며 뜸  인증서 경고를 넘으면 재이동이 일어나
//	                  Cache-Control: max-age=0이 붙습니다.
//
// 둘 다 실제로 겪었습니다. Windows 골든 1회차에 Cache-Control이 붙어
// 있었고, 두 번째로 다시 떠서 넣었습니다. 그때는 눈으로 봐서 알아챘는데,
// 눈은 다음 번에 없을 수 있습니다.

func TestChromeGoldensAreClean(t *testing.T) {
	dir, err := Dir()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	paths, err := filepath.Glob(filepath.Join(dir, "chrome-*.json"))
	if err != nil {
		t.Fatalf("골든 찾기: %v", err)
	}
	if len(paths) == 0 {
		t.Fatal("Chrome 골든이 하나도 없습니다")
	}

	for _, p := range paths {
		t.Run(filepath.Base(p), func(t *testing.T) {
			c, err := Load(p)
			if err != nil {
				t.Fatalf("읽기: %v", err)
			}

			if c.BrowserMajor() == 0 {
				t.Error("브라우저 버전이 없습니다 — 낡았는지 판단할 수 없습니다")
			}
			if c.JS == nil || len(c.JS.Probes) == 0 {
				t.Fatal("JS 프로브가 없습니다 — 2~4층을 견줄 수 없습니다")
			}

			// 사람이 연 브라우저에는 이 흔적이 없어야 합니다.
			//
			// 프로브에는 생긴 시점이 있습니다. since보다 오래된 골든에 그 키가
			// 없는 것은 오염이 아니라 그때 없던 자입니다. 다만 since 이후의
			// 골든에 없으면 낡은 프로브 페이지로 뜬 것이므로 오류입니다.
			for _, tc := range []struct {
				probe string
				want  any
				since int // 이 프로브가 생긴 Chrome 메이저 (0이면 처음부터)
			}{
				{"navigator.webdriver", false, 0},
				{"cdp.error_stack_getter", false, 0},
				{"cdp.proto_proxy_trap", false, 0},
				{"cdp.prepare_stack_trace", false, 152},
				{"webdriver.descriptor", "native-getter", 0},
			} {
				got, ok := c.JS.Probes[tc.probe]
				if !ok {
					if tc.since > 0 && c.BrowserMajor() < tc.since {
						t.Logf("%s 프로브 없음 — Chrome %d 골든이라 정상 (%d부터 생김)",
							tc.probe, c.BrowserMajor(), tc.since)
						continue
					}
					t.Errorf("%s 프로브가 없습니다", tc.probe)
					continue
				}
				if got != tc.want {
					t.Errorf("%s = %v, want %v — 자동화로 뜬 골든일 수 있습니다",
						tc.probe, got, tc.want)
				}
			}

			// 인증서 경고를 통과하며 뜨면 재이동이 붙입니다.
			if c.HTTP != nil {
				for name := range c.HTTP.Headers {
					if strings.EqualFold(name, "Cache-Control") {
						t.Errorf("Cache-Control이 있습니다 (%v) — 인증서 경고를 통과하며 "+
							"뜬 캡처입니다. 예외가 기억된 뒤 다시 뜨십시오.",
							c.HTTP.Headers[name])
					}
				}
			}
		})
	}
}

func TestChromeGoldensCarryNoSecrets(t *testing.T) {
	// 값은 저장 시점에 지워집니다. 지워지지 않은 채 커밋되면 되돌리기
	// 어렵습니다 — 이 저장소에 실제로 관리자 JWT가 들어간 적이 있습니다.
	dir, err := Dir()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	paths, _ := filepath.Glob(filepath.Join(dir, "*.json"))

	for _, p := range paths {
		c, err := Load(p)
		if err != nil || c.HTTP == nil {
			continue
		}
		for name, vals := range c.HTTP.Headers {
			if !strings.EqualFold(name, "Cookie") && !strings.EqualFold(name, "Authorization") {
				continue
			}
			for _, v := range vals {
				if v != "<redacted>" {
					t.Errorf("%s: %s 값이 안 지워졌습니다", filepath.Base(p), name)
				}
			}
		}
	}
}
