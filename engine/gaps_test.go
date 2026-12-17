package engine

import (
	"strings"
	"testing"

	"github.com/nhtakb53/unkongnown/internal/golden"
)

// 기준선과의 차이를 두 부류로 나눠 봅니다.
//
// 전부 0이어야 하는 것은 아닙니다. 화면 크기나 GPU는 기기마다 다르므로
// 기준선과 다른 것이 당연하고, 오히려 항상 같다면 그게 이상합니다.
//
// 반드시 0이어야 하는 것은 "이 브라우저가 자동화되고 있다"를 드러내는
// 항목입니다. 이쪽은 기기와 무관하게 진짜 Chrome과 같아야 합니다.

// criticalPrefixes는 자동화 여부를 드러내는 항목들입니다.
var criticalPrefixes = []string{
	"tls.",                    // 0층 — 실제 Chrome 바이너리를 쓰므로 같아야 함
	"h2.",                     // 0층
	"js.cdp.",                 // 3층 — CDP 프로토콜 흔적
	"js.automation.",          // 2층 — 자동화 도구 전역
	"js.navigator.webdriver",  // 2층
	"js.webdriver.descriptor", // 2층 — 셰임으로 덮었는지
	"js.native.",              // 2층 — 네이티브 함수가 덮어써졌는지
	"js.webgl.get_parameter_native",
	"js.canvas.to_data_url_native",
}

func isCritical(field string) bool {
	for _, p := range criticalPrefixes {
		if strings.HasPrefix(field, p) {
			return true
		}
	}
	return false
}

// splitGaps는 차이를 치명·환경·견줄 수 없음 셋으로 나눕니다.
//
// # 왜 셋인가
//
// 한쪽에만 있는 프로브는 값이 다른 것이 아니라 비교 대상이 없는
// 것입니다. golden은 그것을 Incomparable로 표시하는데, 여기서 그 표시를
// 안 보면 전부 불일치가 됩니다.
//
// 실제로 그랬습니다. 리눅스 러너의 헤드풀 Chrome에는 GPU가 없어 WebGL이
// 아예 안 열리고, 그러면 프로브 페이지의 webgl 블록이 통째로 건너뛰어져
// webgl.get_parameter_native 키가 만들어지지 않습니다. 그 부재를
// "네이티브 함수가 덮어써졌다"로 읽어 자동화 탐지로 올렸습니다. 오탐입니다.
//
// 그렇다고 조용히 버리지는 않습니다. 치명 항목이 견줄 수 없게 되는 것은
// 그 자체로 알아야 할 일이라 따로 세어 남깁니다.
func splitGaps(d golden.Diff) (critical, environmental, incomparable []string) {
	for _, e := range d.Entries {
		switch {
		case e.Equal:
		case e.Incomparable:
			incomparable = append(incomparable, e.Field)
		case isCritical(e.Field):
			critical = append(critical, e.Field)
		default:
			environmental = append(environmental, e.Field)
		}
	}
	return critical, environmental, incomparable
}

// 분류가 맞는지 봅니다. Chrome 없이 돕니다.
//
// 이 분류가 틀리면 판정 전체가 틀립니다. 실제로 견줄 수 없는 항목을
// 불일치로 세는 바람에, GPU가 없는 러너에서 WebGL 프로브가 안 만들어진
// 것을 "자동화가 드러났다"로 올렸습니다.
func TestSplitGapsSeparatesIncomparableFromMismatch(t *testing.T) {
	d := golden.Diff{Entries: []golden.Entry{
		{Field: "js.cdp.error_stack_getter", Equal: true},
		{Field: "tls.ja4"},
		{Field: "js.screen.size"},
		{Field: "js.webgl.get_parameter_native", Incomparable: true},
		{Field: "js.fonts.present", Incomparable: true},
	}}

	crit, env, uncmp := splitGaps(d)

	want := map[string][]string{
		"치명":      {"tls.ja4"},
		"환경":      {"js.screen.size"},
		"견줄 수 없음": {"js.webgl.get_parameter_native", "js.fonts.present"},
	}
	got := map[string][]string{"치명": crit, "환경": env, "견줄 수 없음": uncmp}

	for name, w := range want {
		g := got[name]
		if len(g) != len(w) {
			t.Errorf("%s = %v, want %v", name, g, w)
			continue
		}
		for i := range w {
			if g[i] != w[i] {
				t.Errorf("%s[%d] = %q, want %q", name, i, g[i], w[i])
			}
		}
	}
}

// TestIncomparableCriticalFieldIsNotSilent는 치명 항목을 견줄 수 없게
// 되었을 때 그 사실이 사라지지 않는지 봅니다.
//
// 조용히 빼 버리면 "검사했는데 통과"와 "검사하지 못함"이 같아 보입니다.
func TestIncomparableCriticalFieldIsNotSilent(t *testing.T) {
	d := golden.Diff{Entries: []golden.Entry{
		{Field: "js.cdp.proto_proxy_trap", Incomparable: true},
	}}

	crit, _, uncmp := splitGaps(d)

	if len(crit) != 0 {
		t.Errorf("견줄 수 없는 항목을 치명으로 올렸습니다: %v", crit)
	}
	if len(uncmp) != 1 {
		t.Errorf("견줄 수 없는 항목이 어디에도 안 남았습니다: %v", uncmp)
	}
}

// TestCriticalGapsAreZero는 자동화를 드러내는 항목이 모든 모드에서
// 0인지 확인합니다.
//
// 환경 차이는 세어서 남기기만 합니다. 헤드리스의 화면 크기처럼 바깥에서
// 고칠 수 없는 것이 섞여 있기 때문입니다.
func TestCriticalGapsAreZero(t *testing.T) {
	want, err := golden.Load(mustGoldenPath(t))
	if err != nil {
		t.Skipf("골든 기준선을 읽을 수 없어 건너뜁니다: %v", err)
	}

	// 기준선은 로케일이 ko,en-US,en 인 환경에서 떴습니다.
	const locale = "ko,en-US,en"

	cases := []struct {
		name string
		opts Options
	}{
		{"헤드리스 기본", Options{Headless: true}},
		{"헤드리스 + 로케일", Options{Headless: true, AcceptLanguage: locale}},
		{"헤드풀 + 로케일", Options{Headless: false, AcceptLanguage: locale}},
	}

	type result struct {
		name                    string
		critical, env, uncompar int
	}
	var results []result

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := captureWith(t, tc.name, tc.opts)
			d := golden.Compare(want, c)
			crit, env, uncmp := splitGaps(d)
			results = append(results, result{tc.name, len(crit), len(env), len(uncmp)})

			if len(crit) > 0 {
				t.Errorf("자동화를 드러내는 차이가 남음: %v", crit)
			}
			t.Logf("치명 %d개 · 환경 %d개 · 견줄 수 없음 %d개", len(crit), len(env), len(uncmp))
			for _, f := range env {
				t.Logf("  환경 차이: %s", f)
			}
			// 견줄 수 없는 것도 남깁니다. 안 보이면 "검사했는데 통과"와
			// "검사하지 못함"이 같아 보입니다.
			for _, f := range uncmp {
				t.Logf("  견줄 수 없음: %s", f)
			}
		})
	}

	t.Log("")
	t.Log("=== 모드별 기준선 대비 차이 ===")
	t.Logf("%-22s %8s %8s %12s", "모드", "치명", "환경", "견줄 수 없음")
	for _, r := range results {
		t.Logf("%-22s %8d %8d %12d", r.name, r.critical, r.env, r.uncompar)
	}
}

// TestLocaleOptionClosesGap은 AcceptLanguage 옵션이 실제로 로케일 관련
// 차이를 없애는지 확인합니다.
func TestLocaleOptionClosesGap(t *testing.T) {
	c := captureWith(t, "로케일 지정", Options{
		Headless:       true,
		AcceptLanguage: "ko,en-US,en",
	})

	if got := c.HTTP.Headers["Accept-Language"]; len(got) == 0 ||
		got[0] != "ko,en-US;q=0.9,en;q=0.8" {
		t.Errorf("Accept-Language = %v", got)
	}
	if got := c.JS.Value("navigator.language"); got != "ko" {
		t.Errorf("navigator.language = %q, want ko", got)
	}
	if got := c.JS.Value("navigator.languages"); got != "[ko, en-US, en]" {
		t.Errorf("navigator.languages = %q, want [ko, en-US, en]", got)
	}
}

// TestHeadlessUAFixKeepsClientHints는 UA 교정이 클라이언트 힌트를
// 망가뜨리지 않는지 확인합니다.
//
// Emulation.setUserAgentOverride를 쓰면 userAgentMetadata를 함께 주지 않는
// 한 힌트가 통째로 비워집니다. Chrome이라고 주장하면서 sec-ch-ua를 안 보내는
// 브라우저는 없으므로, 그 상태는 교정 전보다 오히려 나쁩니다.
func TestHeadlessUAFixKeepsClientHints(t *testing.T) {
	c := captureWith(t, "헤드리스 UA 교정", Options{Headless: true})

	if strings.Contains(c.HTTP.UserAgent, "Headless") {
		t.Errorf("UA에 헤드리스 표시가 남음: %s", c.HTTP.UserAgent)
	}
	if got := c.JS.Value("navigator.user_agent"); strings.Contains(got, "Headless") {
		t.Errorf("navigator.userAgent에 헤드리스 표시가 남음: %s", got)
	}

	// 힌트가 살아 있어야 합니다.
	if got := c.JS.Value("navigator.ua_data_brands"); got == "[]" || got == "" {
		t.Error("클라이언트 힌트 브랜드가 비었음 — UA만 고치고 힌트를 잃음")
	}
	if got := c.JS.Value("navigator.ua_data_platform"); got == "" || got == "null" {
		t.Errorf("ua_data_platform이 비었음: %q", got)
	}
	if len(c.HTTP.Headers["Sec-Ch-Ua"]) == 0 {
		t.Error("Sec-Ch-Ua 헤더가 사라짐")
	}

	// 대조군: 교정을 끄면 헤드리스 표시가 남아 있어야 합니다.
	off := captureWith(t, "UA 교정 끔", Options{Headless: true, NoUserAgentFix: true})
	if !strings.Contains(off.HTTP.UserAgent, "Headless") {
		t.Error("대조군에 헤드리스 표시가 없음 — 이 검사가 아무것도 증명하지 못함")
	}
}
