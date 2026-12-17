package golden

import (
	"bytes"
	"github.com/nhtakb53/unkongnown/internal/jsprobe"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/h2fp"
	"github.com/nhtakb53/unkongnown/internal/ja4"
	"github.com/nhtakb53/unkongnown/internal/probe"
)

// chromeGolden은 저장소에 커밋된 실제 Chrome 기준선의 경로입니다.
const chromeGolden = "../../testdata/golden/chrome-152-darwin.json"

// sample은 테스트용 캡처를 만듭니다. mutate로 일부 값을 바꿔 비교 대상을 만듭니다.
func sample(label string, mutate func(*probe.Capture)) *probe.Capture {
	c := &probe.Capture{
		Label:      label,
		CapturedAt: time.Date(2026, 8, 13, 12, 0, 0, 0, time.UTC),
		Network: &probe.Network{
			ALPN:       "h2",
			CipherName: "TLS_AES_128_GCM_SHA256",
			RemoteAddr: "127.0.0.1:1234",
			JA4: ja4.Fingerprint{
				JA4:            "t13d1516h2_8daaf6152771_806a8c22fdea",
				JA4R:           "t13d1516h2_1301,1302,1303_000a,000b,0017_0403,0804",
				Protocol:       "t",
				TLSVersion:     "13",
				SNI:            "d",
				CipherCount:    3,
				ExtensionCount: 3,
				ALPNChars:      "h2",
			},
		},
		HTTP2: &h2fp.Fingerprint{
			Settings: []h2fp.Setting{
				{ID: 0x1, Name: "HEADER_TABLE_SIZE", Value: 65536},
				{ID: 0x2, Name: "ENABLE_PUSH", Value: 0},
			},
			WindowUpdate:      15663105,
			PseudoHeaderOrder: []string{":method", ":authority", ":scheme", ":path"},
			HeaderOrder:       []string{"user-agent", "accept"},
			Akamai:            "1:65536,2:0|15663105|0|m,a,s,p",
		},
		HTTP: &probe.HTTP{
			Proto:       "HTTP/2.0",
			Method:      "GET",
			Host:        "localhost:8443",
			Path:        "/",
			UserAgent:   "Chrome/151",
			HeaderNames: []string{"Accept", "User-Agent"},
			HeaderOrder: []string{"user-agent", "accept"},
			Headers: map[string][]string{
				"Accept":     {"text/html"},
				"User-Agent": {"Chrome/151"},
			},
		},
	}
	if mutate != nil {
		mutate(c)
	}
	return c
}

func TestSaveLoadRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "cap.json")
	want := sample("원본", nil)

	if err := Save(path, want); err != nil {
		t.Fatalf("Save: %v", err)
	}
	got, err := Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if got.Label != want.Label {
		t.Errorf("Label = %q, want %q", got.Label, want.Label)
	}
	if got.Network.JA4.JA4 != want.Network.JA4.JA4 {
		t.Errorf("JA4 = %q, want %q", got.Network.JA4.JA4, want.Network.JA4.JA4)
	}
	if got.Network.JA4.JA4R != want.Network.JA4.JA4R {
		t.Errorf("JA4R = %q, want %q", got.Network.JA4.JA4R, want.Network.JA4.JA4R)
	}
	if !got.CapturedAt.Equal(want.CapturedAt) {
		t.Errorf("CapturedAt = %v, want %v", got.CapturedAt, want.CapturedAt)
	}

	// 왕복한 캡처는 원본과 완전히 같아야 합니다.
	if d := Compare(want, got); !d.Equal() {
		var b bytes.Buffer
		d.Write(&b, false)
		t.Errorf("왕복 후 차이가 생김:\n%s", b.String())
	}
}

func TestCompareIdentical(t *testing.T) {
	d := Compare(sample("a", nil), sample("b", nil))
	if !d.Equal() {
		t.Errorf("같은 내용인데 %d개 불일치", d.Mismatches())
	}
	if len(d.Entries) == 0 {
		t.Error("검사 항목이 하나도 없음")
	}
}

func TestCompareCipherSetDiff(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		// 1303을 빼고 c02b를 넣습니다.
		c.Network.JA4.JA4R = "t13d1516h2_1301,1302,c02b_000a,000b,0017_0403,0804"
	})

	d := Compare(want, got)
	e := findEntry(t, d, "tls.ciphers")

	if e.Equal {
		t.Fatal("암호 목록이 다른데 일치로 판정됨")
	}
	if !e.IsSet {
		t.Fatal("암호 비교는 집합 비교여야 함")
	}
	if len(e.OnlyWant) != 1 || e.OnlyWant[0] != "1303" {
		t.Errorf("OnlyWant = %v, want [1303]", e.OnlyWant)
	}
	if len(e.OnlyGot) != 1 || e.OnlyGot[0] != "c02b" {
		t.Errorf("OnlyGot = %v, want [c02b]", e.OnlyGot)
	}
	if e.WantSize != 3 || e.GotSize != 3 {
		t.Errorf("크기 = %d/%d, want 3/3", e.WantSize, e.GotSize)
	}
}

func TestCompareHeaderDiff(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		c.HTTP.HeaderNames = []string{"User-Agent"}
		c.HTTP.Headers = map[string][]string{"User-Agent": {"Go-http-client/2.0"}}
		c.HTTP.UserAgent = "Go-http-client/2.0"
	})

	d := Compare(want, got)

	names := findEntry(t, d, "http.header_names")
	if names.Equal {
		t.Error("헤더 목록이 다른데 일치로 판정됨")
	}
	if len(names.OnlyWant) != 1 || names.OnlyWant[0] != "Accept" {
		t.Errorf("OnlyWant = %v, want [Accept]", names.OnlyWant)
	}

	ua := findEntry(t, d, "http.header.User-Agent")
	if ua.Equal {
		t.Error("User-Agent 값이 다른데 일치로 판정됨")
	}
	if ua.Got != "Go-http-client/2.0" {
		t.Errorf("Got = %q", ua.Got)
	}
}

// TestCompareSettingsOrderMatters는 SETTINGS의 원소가 같아도 순서가 다르면
// 불일치로 잡히는지 확인합니다. 집합 비교로 처리하면 이 차이를 놓칩니다.
func TestCompareSettingsOrderMatters(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		s := c.HTTP2.Settings
		c.HTTP2.Settings = []h2fp.Setting{s[1], s[0]} // 순서만 뒤집습니다.
	})

	e := findEntry(t, Compare(want, got), "h2.settings")
	if e.Equal {
		t.Error("SETTINGS 순서가 다른데 일치로 판정됨")
	}
	if !e.IsSeq {
		t.Error("SETTINGS는 순열 비교여야 함")
	}
}

// TestComparePseudoHeaderOrder는 의사헤더 순서 차이를 잡는지 확인합니다.
// Chrome은 m,a,s,p / Firefox는 m,p,a,s 이므로 이 항목만으로 구분됩니다.
func TestComparePseudoHeaderOrder(t *testing.T) {
	want := sample("chrome", nil)
	got := sample("firefox", func(c *probe.Capture) {
		c.HTTP2.PseudoHeaderOrder = []string{":method", ":path", ":authority", ":scheme"}
	})

	e := findEntry(t, Compare(want, got), "h2.pseudo_header_order")
	if e.Equal {
		t.Error("의사헤더 순서가 다른데 일치로 판정됨")
	}
	if len(e.GotSeq) != 4 || e.GotSeq[1] != ":path" {
		t.Errorf("GotSeq = %v", e.GotSeq)
	}
}

// TestCompareHeaderOrderMatters는 같은 헤더를 보내더라도 순서가 다르면
// 잡히는지 확인합니다. 집합 비교(header_names)는 이걸 통과시킵니다.
func TestCompareHeaderOrderMatters(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		c.HTTP.HeaderOrder = []string{"accept", "user-agent"} // 뒤집힘
	})

	d := Compare(want, got)

	if e := findEntry(t, d, "http.header_names"); !e.Equal {
		t.Error("헤더 이름 집합은 같아야 함")
	}
	if e := findEntry(t, d, "http.header_order"); e.Equal {
		t.Error("헤더 순서가 다른데 일치로 판정됨")
	}
}

// TestCompareDetectsMissingH2는 한쪽만 HTTP/2로 붙은 경우를 잡는지 봅니다.
func TestCompareDetectsMissingH2(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) { c.HTTP2 = nil })

	e := findEntry(t, Compare(want, got), "h2.present")
	if e.Equal {
		t.Error("한쪽만 h2인데 일치로 판정됨")
	}
}

// TestCompareIgnoresVolatileFields는 매 접속마다 달라지는 값(포트, 시각)이
// 비교 대상에 들어가지 않는지 확인합니다. 들어가면 diff가 늘 실패합니다.
func TestCompareIgnoresVolatileFields(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		c.Network.RemoteAddr = "127.0.0.1:59999"
		c.CapturedAt = time.Now()
		c.HTTP.Host = "127.0.0.1:9999"
	})

	if d := Compare(want, got); !d.Equal() {
		var b bytes.Buffer
		d.Write(&b, false)
		t.Errorf("변동성 필드 때문에 불일치가 발생함:\n%s", b.String())
	}
}

func TestDiffWriteOutput(t *testing.T) {
	want := sample("golden", nil)
	got := sample("actual", func(c *probe.Capture) {
		c.Network.JA4.JA4 = "t13d1312h2_deadbeef0000_cafebabe1111"
	})

	var b bytes.Buffer
	Compare(want, got).Write(&b, false)
	out := b.String()

	for _, sub := range []string{"tls.ja4", "golden", "actual", "불일치"} {
		if !strings.Contains(out, sub) {
			t.Errorf("출력에 %q가 없음:\n%s", sub, out)
		}
	}
}

// TestChromeGoldenFileLoads는 커밋된 실제 Chrome 기준선이 여전히 읽히는지
// 확인합니다. Capture 구조체를 바꾸면서 골든 파일을 조용히 무효화하는 사고를
// 막기 위한 회귀 테스트입니다.
func TestChromeGoldenFileLoads(t *testing.T) {
	c, err := Load(chromeGolden)
	if err != nil {
		t.Fatalf("골든 파일을 읽지 못함: %v", err)
	}

	if c.Network == nil || c.HTTP == nil {
		t.Fatal("Network 또는 HTTP가 비어 있음 — 구조체 변경으로 무효화되었을 수 있음")
	}
	if !strings.HasPrefix(c.Network.JA4.JA4, "t13d") {
		t.Errorf("JA4 = %q, TLS1.3 + SNI 이므로 t13d로 시작해야 함", c.Network.JA4.JA4)
	}
	if !strings.Contains(c.HTTP.UserAgent, "Chrome") {
		t.Errorf("User-Agent에 Chrome이 없음: %q", c.HTTP.UserAgent)
	}

	// JA4_r이 4구획으로 분해되어야 diff의 집합 비교가 동작합니다.
	raw, err := ja4.ParseR(c.Network.JA4.JA4R)
	if err != nil {
		t.Fatalf("JA4_r 분해 실패: %v", err)
	}
	if len(raw.Ciphers) == 0 || len(raw.Extensions) == 0 {
		t.Errorf("암호/확장 목록이 비어 있음: %+v", raw)
	}

	// HTTP/2 지문도 기준선에 들어 있어야 합니다.
	if c.HTTP2 == nil {
		t.Fatal("HTTP/2 지문이 없음 — 골든을 다시 떠야 합니다 (make golden)")
	}
	if len(c.HTTP2.PseudoHeaderOrder) != 4 {
		t.Errorf("의사헤더 %d개, want 4: %v",
			len(c.HTTP2.PseudoHeaderOrder), c.HTTP2.PseudoHeaderOrder)
	}
	// Chrome의 의사헤더 순서는 m,a,s,p로 고정입니다.
	if got := c.HTTP2.Akamai[strings.LastIndex(c.HTTP2.Akamai, "|")+1:]; got != "m,a,s,p" {
		t.Errorf("Chrome 의사헤더 순서 = %q, want m,a,s,p", got)
	}
	if len(c.HTTP.HeaderOrder) == 0 {
		t.Error("헤더 전송 순서가 비어 있음")
	}

	// 골든은 자기 자신과 비교했을 때 반드시 일치해야 합니다.
	if d := Compare(c, c); !d.Equal() {
		t.Errorf("골든이 자기 자신과 불일치 — 비교 로직에 결함이 있음")
	}

	t.Logf("기준선: %s", c.Label)
	t.Logf("  JA4      %s", c.Network.JA4.JA4)
	t.Logf("  암호 %d개, 확장 %d개", len(raw.Ciphers), len(raw.Extensions))
	t.Logf("  h2       %s", c.HTTP2.Akamai)
}

func findEntry(t *testing.T, d Diff, field string) Entry {
	t.Helper()
	for _, e := range d.Entries {
		if e.Field == field {
			return e
		}
	}
	t.Fatalf("비교 항목 %q를 찾을 수 없음", field)
	return Entry{}
}

// --- 견줄 수 없는 항목 ---

// TestProbeOnlyInActualIsIncomparable은 골든에 없는 프로브를 불일치로
// 세지 않는지 봅니다.
//
// 골든을 뜬 뒤에 프로브가 추가되면 옛 골든에는 그 항목이 아예 없습니다.
// 그것을 불일치로 세면 실제보다 나빠 보이고, 프로브는 앞으로도 늘어나므로
// 골든을 다시 뜨는 것으로는 계속 해결되지 않습니다.
func TestProbeOnlyInActualIsIncomparable(t *testing.T) {
	want := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "같음",
	}}}
	got := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "같음",
		"b": "골든에 없는 새 프로브",
	}}}

	d := Compare(want, got)
	if d.Mismatches() != 0 {
		t.Errorf("불일치 %d개 — 견줄 수 없는 항목을 세고 있습니다", d.Mismatches())
	}
	if d.Incomparables() != 1 {
		t.Errorf("견줄 수 없는 항목 %d개, want 1", d.Incomparables())
	}
	if !d.Equal() {
		t.Error("실제 차이가 없는데 Equal이 거짓")
	}
}

// TestProbeOnlyInGoldenIsIncomparable은 반대쪽도 같은지 봅니다.
func TestProbeOnlyInGoldenIsIncomparable(t *testing.T) {
	want := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "같음",
		"b": "이번엔 안 잰 것",
	}}}
	got := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "같음",
	}}}

	d := Compare(want, got)
	if d.Mismatches() != 0 {
		t.Errorf("불일치 %d개, want 0", d.Mismatches())
	}
	if d.Incomparables() != 1 {
		t.Errorf("견줄 수 없는 항목 %d개, want 1", d.Incomparables())
	}
}

// TestRealDifferenceStillCounts는 양쪽에 다 있는데 값이 다르면 계속
// 세는지 봅니다. 안 그러면 자가 아무것도 못 잡습니다.
func TestRealDifferenceStillCounts(t *testing.T) {
	want := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "골든값",
		"c": "골든에만",
	}}}
	got := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "다른값",
		"b": "실측에만",
	}}}

	d := Compare(want, got)
	if d.Mismatches() != 1 {
		t.Errorf("불일치 %d개, want 1 (a만)", d.Mismatches())
	}
	if d.Incomparables() != 2 {
		t.Errorf("견줄 수 없는 항목 %d개, want 2 (b와 c)", d.Incomparables())
	}
	if d.Equal() {
		t.Error("값이 다른데 Equal이 참")
	}
}

// TestIncomparableStillShowsInReport는 세지 않아도 보고서에서 사라지지
// 않는지 봅니다. 안 보이면 골든이 낡은 것을 눈치채지 못합니다.
func TestIncomparableStillShowsInReport(t *testing.T) {
	want := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{"a": "x"}}}
	got := &probe.Capture{JS: &jsprobe.Result{Probes: map[string]any{
		"a": "x", "새프로브": "y",
	}}}

	var b strings.Builder
	Compare(want, got).Write(&b, false)
	out := b.String()

	if !strings.Contains(out, "새프로브") {
		t.Errorf("견줄 수 없는 항목이 보고서에서 사라짐:\n%s", out)
	}
	if !strings.Contains(out, "견줄 수 없") {
		t.Errorf("왜 안 셌는지 설명이 없음:\n%s", out)
	}
}

// --- 골든이 낡았는지 ---
//
// Chrome은 조용히 자동 업데이트됩니다. 그러면 버전 때문에 생긴 차이가
// 엔진 때문에 생긴 차이와 같은 모양으로 섞여 나옵니다. 원인을 먼저
// 말해 주지 않으면 멀쩡한 엔진을 의심하게 됩니다.

func TestStaleGoldenIsCalledOut(t *testing.T) {
	want := sample("golden", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151, Full: "151.0.7922.138"}
	})
	got := sample("actual", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 152, Full: "152.0.8000.10"}
	})

	d := Compare(want, got)
	if !d.Stale() {
		t.Fatalf("151과 152를 견주는데 낡음으로 안 봅니다 (want=%d got=%d)",
			d.WantBrowser, d.GotBrowser)
	}

	var buf bytes.Buffer
	d.Write(&buf, false)
	out := buf.String()

	// 숫자는 경고 줄 *안에* 있어야 합니다. 출력 어딘가에 있는 것으로는
	// 모자랍니다 — 판정 옆 각주에도 같은 숫자가 나오므로, 그것까지 세면
	// 정작 경고에서 숫자가 빠져도 시험이 통과합니다.
	var warn string
	for _, ln := range strings.Split(out, "\n") {
		if strings.Contains(ln, "낡았습니다") {
			warn = ln
			break
		}
	}
	if warn == "" {
		t.Fatalf("낡았다는 말이 없습니다:\n%s", out)
	}
	for _, v := range []string{"151", "152"} {
		if !strings.Contains(warn, v) {
			t.Errorf("경고 줄에 어느 버전인지 안 나옵니다 (%s 없음): %q", v, warn)
		}
	}
}

// TestStaleWarningComesBeforeDiffs는 경고가 차이 목록보다 먼저 나오는지 봅니다.
//
// 뒤에 붙이면 사람이 이미 불일치를 훑으며 틀린 가설을 세운 뒤입니다.
// 경고의 값은 내용이 아니라 위치에 있습니다.
func TestStaleWarningComesBeforeDiffs(t *testing.T) {
	want := sample("golden", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151}
	})
	got := sample("actual", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 152}
		c.Network.JA4.JA4 = "t13d1517h2_다른값_다른값"
		c.HTTP.UserAgent = "Chrome/152.0.0.0 Safari/537.36"
	})

	var buf bytes.Buffer
	Compare(want, got).Write(&buf, false)
	out := buf.String()

	warn := strings.Index(out, "낡았습니다")
	firstDiff := strings.Index(out, "✗")
	if warn < 0 {
		t.Fatalf("경고가 없습니다:\n%s", out)
	}
	if firstDiff < 0 {
		t.Fatalf("차이가 하나도 없어 순서를 볼 수 없습니다:\n%s", out)
	}
	if warn > firstDiff {
		t.Errorf("경고가 차이 목록 뒤에 나옵니다 (경고 %d, 첫 차이 %d):\n%s",
			warn, firstDiff, out)
	}
}

// TestStaleNoteRepeatsAtSummary는 판정 옆에도 한 번 더 나오는지 봅니다.
// -all로 돌리면 위쪽 경고가 화면 밖으로 밀려납니다.
func TestStaleNoteRepeatsAtSummary(t *testing.T) {
	want := sample("golden", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151}
	})
	got := sample("actual", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 152}
		c.HTTP.UserAgent = "Chrome/152.0.0.0 Safari/537.36"
	})

	var buf bytes.Buffer
	Compare(want, got).Write(&buf, true)

	// 판정 줄을 찾고, 그보다 뒤에 각주가 있어야 합니다.
	lines := strings.Split(buf.String(), "\n")
	verdict := -1
	for i, ln := range lines {
		if strings.Contains(ln, "개 불일치 /") {
			verdict = i
			break
		}
	}
	if verdict < 0 {
		t.Fatalf("판정 줄을 찾지 못했습니다:\n%s", buf.String())
	}

	found := false
	for _, ln := range lines[verdict+1:] {
		if strings.Contains(ln, "기준선 Chrome 151") {
			found = true
		}
	}
	if !found {
		t.Errorf("판정 뒤에 버전 각주가 없습니다:\n%s",
			strings.Join(lines[verdict:], "\n"))
	}
}

// TestStaleDetectedFromUAAlone은 browser 필드가 없는 옛 골든도 잡히는지 봅니다.
//
// 저장소의 골든 넷 중 셋에는 browser 필드가 없습니다. UA로 물러설 수
// 없으면 정작 오래된 것들이 검사에서 빠집니다.
func TestStaleDetectedFromUAAlone(t *testing.T) {
	want := sample("golden", nil) // UA "Chrome/151", browser 필드 없음
	got := sample("actual", func(c *probe.Capture) {
		c.HTTP.UserAgent = "Chrome/152.0.0.0 Safari/537.36"
	})

	d := Compare(want, got)
	if d.WantBrowser != 151 || d.GotBrowser != 152 {
		t.Fatalf("UA에서 버전을 못 뽑았습니다: want=%d got=%d",
			d.WantBrowser, d.GotBrowser)
	}
	if !d.Stale() {
		t.Error("UA만으로는 낡음을 못 봅니다")
	}
}

// TestPatchDifferenceIsNotStale은 패치 차이로는 경고하지 않는지 봅니다.
//
// Chrome은 몇 주에 한 번 패치를 냅니다. 그때마다 다시 뜨라고 하면
// 아무도 안 지킵니다.
func TestPatchDifferenceIsNotStale(t *testing.T) {
	want := sample("golden", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151, Full: "151.0.7922.138"}
	})
	got := sample("actual", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151, Full: "151.0.7999.40"}
	})

	d := Compare(want, got)
	if d.Stale() {
		t.Error("패치 차이를 낡음으로 봅니다")
	}
	var buf bytes.Buffer
	d.Write(&buf, false)
	if strings.Contains(buf.String(), "낡았") {
		t.Errorf("패치 차이인데 경고가 뜹니다:\n%s", buf.String())
	}
}

// TestUnknownBrowserIsNotStale은 버전을 모를 때 침묵하는지 봅니다.
//
// Go 표준 클라이언트와 Engine A에는 브라우저 버전이라는 것이 없습니다.
// 그것을 낡음으로 보면 정상 비교마다 경고가 뜨고, 늘 뜨는 경고는
// 아무도 안 읽습니다.
func TestUnknownBrowserIsNotStale(t *testing.T) {
	want := sample("golden", func(c *probe.Capture) {
		c.Browser = &browser.Version{Major: 151}
	})
	got := sample("actual", func(c *probe.Capture) {
		c.HTTP.UserAgent = "Go-http-client/2.0"
	})

	d := Compare(want, got)
	if d.GotBrowser != 0 {
		t.Fatalf("브라우저가 아닌데 버전이 잡혔습니다: %d", d.GotBrowser)
	}
	if d.Stale() {
		t.Error("버전을 모르는데 낡음이라고 합니다")
	}
	var buf bytes.Buffer
	d.Write(&buf, false)
	if strings.Contains(buf.String(), "낡았") {
		t.Errorf("버전을 모르는데 경고가 뜹니다:\n%s", buf.String())
	}
}
