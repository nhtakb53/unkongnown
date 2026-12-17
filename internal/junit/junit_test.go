package junit

import (
	"encoding/xml"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// stream은 go test -json이 낼 법한 줄들을 만듭니다.
func stream(lines ...string) string { return strings.Join(lines, "\n") + "\n" }

func ev(action, pkg, test, output string, elapsed float64) string {
	var b strings.Builder
	b.WriteString(`{"Action":"` + action + `","Package":"` + pkg + `"`)
	if test != "" {
		b.WriteString(`,"Test":"` + test + `"`)
	}
	if output != "" {
		o, _ := xmlEscapeJSON(output)
		b.WriteString(`,"Output":` + o)
	}
	if elapsed > 0 {
		b.WriteString(`,"Elapsed":` + secs(elapsed))
	}
	b.WriteString(`}`)
	return b.String()
}

func xmlEscapeJSON(s string) (string, error) {
	b, err := marshalJSONString(s)
	return b, err
}

func marshalJSONString(s string) (string, error) {
	// 테스트 안에서만 쓰는 최소 인코더입니다.
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", `\n`, "\t", `\t`)
	return `"` + r.Replace(s) + `"`, nil
}

func convert(t *testing.T, in string, opts Options) *Suites {
	t.Helper()
	s, err := Convert(strings.NewReader(in), opts)
	if err != nil {
		t.Fatalf("Convert: %v", err)
	}
	return s
}

func TestConvertCountsResults(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestPass", "", 0),
		ev("pass", "pkg/a", "TestPass", "", 0.5),
		ev("run", "pkg/a", "TestFail", "", 0),
		ev("output", "pkg/a", "TestFail", "    a_test.go:9: 기대 3, 실제 4\n", 0),
		ev("fail", "pkg/a", "TestFail", "", 1.25),
		ev("run", "pkg/a", "TestSkip", "", 0),
		ev("output", "pkg/a", "TestSkip", "    a_test.go:20: 환경 없음\n", 0),
		ev("skip", "pkg/a", "TestSkip", "", 0),
		ev("pass", "pkg/a", "", "", 2.0),
	)

	s := convert(t, in, Options{})

	if s.Tests != 3 || s.Failures != 1 || s.Skipped != 1 {
		t.Errorf("합계 tests=%d failures=%d skipped=%d, want 3/1/1",
			s.Tests, s.Failures, s.Skipped)
	}
	if len(s.Suites) != 1 || s.Suites[0].Name != "pkg/a" {
		t.Fatalf("스위트 = %+v", s.Suites)
	}
	if got := s.Suites[0].Time; got != "2.000" {
		t.Errorf("패키지 시간 = %q, want 2.000", got)
	}

	byName := map[string]Case{}
	for _, c := range s.Suites[0].Cases {
		byName[c.Name] = c
	}

	if c := byName["TestPass"]; c.Failure != nil || c.Skipped != nil || c.Time != "0.500" {
		t.Errorf("통과 케이스가 이상함: %+v", c)
	}
	if c := byName["TestFail"]; c.Failure == nil {
		t.Error("실패가 failure로 안 나옴")
	} else if !strings.Contains(c.Failure.Message, "기대 3, 실제 4") {
		t.Errorf("실패 메시지 = %q", c.Failure.Message)
	}
	if c := byName["TestSkip"]; c.Skipped == nil {
		t.Error("건너뜀이 skipped로 안 나옴")
	} else if !strings.Contains(c.Skipped.Message, "환경 없음") {
		t.Errorf("건너뜀 메시지 = %q", c.Skipped.Message)
	}
}

// TestConvertKeepsSubtests는 하위 테스트가 따로 세어지는지 봅니다.
// 합쳐 버리면 어느 하위가 죽었는지 CI에서 못 봅니다.
func TestConvertKeepsSubtests(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestX", "", 0),
		ev("run", "pkg/a", "TestX/하위1", "", 0),
		ev("pass", "pkg/a", "TestX/하위1", "", 0.1),
		ev("run", "pkg/a", "TestX/하위2", "", 0),
		ev("output", "pkg/a", "TestX/하위2", "    x_test.go:3: 터짐\n", 0),
		ev("fail", "pkg/a", "TestX/하위2", "", 0.2),
		ev("fail", "pkg/a", "TestX", "", 0.3),
		ev("fail", "pkg/a", "", "", 0.4),
	)

	s := convert(t, in, Options{})
	if s.Tests != 3 {
		t.Errorf("테스트 수 = %d, want 3 (부모 + 하위 둘)", s.Tests)
	}

	var names []string
	for _, c := range s.Suites[0].Cases {
		names = append(names, c.Name)
	}
	want := "TestX,TestX/하위1,TestX/하위2"
	if got := strings.Join(names, ","); got != want {
		t.Errorf("케이스 = %q, want %q (등장 순서 보존)", got, want)
	}
}

// TestConvertSurfacesBuildFailure는 빌드 오류가 사라지지 않는지 봅니다.
//
// 테스트가 하나도 안 돈 채 패키지만 실패하면, 순진한 변환기는 "0건 통과"
// 리포트를 냅니다. CI는 초록불을 켜고 아무도 눈치채지 못합니다.
func TestConvertSurfacesBuildFailure(t *testing.T) {
	in := stream(
		ev("output", "pkg/broken", "", "# pkg/broken\n", 0),
		ev("output", "pkg/broken", "", "./x.go:7:2: undefined: 없는함수\n", 0),
		ev("fail", "pkg/broken", "", "", 0.02),
	)

	s := convert(t, in, Options{})
	if s.Tests != 1 || s.Failures != 1 {
		t.Fatalf("빌드 오류가 안 잡힘: tests=%d failures=%d", s.Tests, s.Failures)
	}
	body := s.Suites[0].Cases[0].Failure.Body
	if !strings.Contains(body, "undefined: 없는함수") {
		t.Errorf("컴파일러 메시지가 안 실림: %q", body)
	}
}

// TestConvertFlagsUnreportedTest는 결과가 안 온 테스트를 실패로 보는지
// 봅니다. 패닉으로 러너가 죽으면 마지막 테스트에 pass/fail이 안 옵니다.
func TestConvertFlagsUnreportedTest(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestPanics", "", 0),
		ev("output", "pkg/a", "TestPanics", "panic: 어이쿠\n", 0),
	)

	s := convert(t, in, Options{})
	c := s.Suites[0].Cases[0]
	if c.Failure == nil {
		t.Fatal("결과 없는 테스트가 통과로 처리됨")
	}
	if !strings.Contains(c.Failure.Body, "panic: 어이쿠") {
		t.Errorf("패닉 출력이 안 실림: %q", c.Failure.Body)
	}
}

// TestConvertTolreatesGarbageLines는 JSON이 아닌 줄이 섞여도 리포트를
// 잃지 않는지 봅니다. go test는 -json에서도 평문을 섞을 때가 있습니다.
func TestConvertToleratesGarbageLines(t *testing.T) {
	in := stream(
		"이건 JSON이 아님",
		ev("run", "pkg/a", "TestX", "", 0),
		"{깨진 JSON",
		ev("pass", "pkg/a", "TestX", "", 0.1),
	)

	s := convert(t, in, Options{})
	if s.Tests != 1 {
		t.Errorf("쓰레기 줄 때문에 결과를 잃음: tests=%d", s.Tests)
	}
}

// TestConvertLinksArtifacts는 증거 경로가 실패에 붙는지 봅니다.
func TestConvertLinksArtifacts(t *testing.T) {
	dir := t.TempDir()
	art := filepath.Join(dir, "TestBrowser_로그인")
	if err := os.MkdirAll(art, 0o755); err != nil {
		t.Fatal(err)
	}

	in := stream(
		ev("run", "pkg/a", "TestBrowser/로그인", "", 0),
		ev("output", "pkg/a", "TestBrowser/로그인", "    b_test.go:9: 안 뜸\n", 0),
		ev("fail", "pkg/a", "TestBrowser/로그인", "", 1.0),
	)

	s := convert(t, in, Options{ArtifactDir: dir})
	f := s.Suites[0].Cases[0].Failure
	if f == nil {
		t.Fatal("실패가 없음")
	}
	if !strings.Contains(f.Message, art) {
		t.Errorf("증거 경로가 메시지에 없음: %q", f.Message)
	}
	if !strings.Contains(f.Body, art) {
		t.Errorf("증거 경로가 본문에 없음: %q", f.Body)
	}
}

// TestConvertSkipsMissingArtifacts는 증거가 없을 때 엉뚱한 경로를 붙이지
// 않는지 봅니다. 없는 경로를 적으면 CI에서 헛걸음을 시킵니다.
func TestConvertSkipsMissingArtifacts(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestNoArt", "", 0),
		ev("fail", "pkg/a", "TestNoArt", "", 1.0),
	)
	s := convert(t, in, Options{ArtifactDir: t.TempDir()})
	if msg := s.Suites[0].Cases[0].Failure.Message; strings.Contains(msg, "증거") {
		t.Errorf("없는 증거를 가리킴: %q", msg)
	}
}

// TestOutputIsValidXML은 결과물이 실제로 파싱되는지 봅니다.
// 제어 문자가 하나만 섞여도 CI 파서는 파일 전체를 거부합니다.
func TestOutputIsValidXML(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestNasty", "", 0),
		ev("output", "pkg/a", "TestNasty", "제어문자\x00\x1b[31m빨강\x1b[0m 그리고 <태그> & \"따옴표\"\n", 0),
		ev("fail", "pkg/a", "TestNasty", "", 0.1),
	)

	s := convert(t, in, Options{})
	var b strings.Builder
	if _, err := s.WriteTo(&b); err != nil {
		t.Fatalf("WriteTo: %v", err)
	}

	var back Suites
	if err := xml.Unmarshal([]byte(b.String()), &back); err != nil {
		t.Fatalf("결과물이 XML로 안 읽힘: %v\n---\n%s", err, b.String())
	}
	if back.Failures != 1 {
		t.Errorf("왕복 후 failures = %d, want 1", back.Failures)
	}
	if strings.ContainsRune(b.String(), 0x00) {
		t.Error("NUL이 그대로 남음")
	}
	// 이스케이프는 인코더가 합니다. 날 것의 <태그>가 남으면 안 됩니다.
	if strings.Contains(b.String(), "<태그>") {
		t.Error("꺾쇠가 이스케이프되지 않음")
	}
}

func TestSanitize(t *testing.T) {
	tests := map[string]string{
		"평범":            "평범",
		"탭\t줄\n복귀\r":    "탭\t줄\n복귀\r",
		"널\x00바이트":      "널바이트",
		"이스케이프\x1b[31m": "이스케이프[31m",
		"삭제\x7f문자":      "삭제문자",
	}
	for in, want := range tests {
		if got := sanitize(in); got != want {
			t.Errorf("sanitize(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestTruncate(t *testing.T) {
	// 한글이 잘려 깨지면 안 됩니다. 바이트가 아니라 룬 기준이어야 합니다.
	if got := truncate("가나다라마", 3); got != "가나다…" {
		t.Errorf("truncate = %q, want 가나다…", got)
	}
	if got := truncate("짧음", 10); got != "짧음" {
		t.Errorf("짧은 문자열이 잘림: %q", got)
	}
}

// TestSummarizeSkipsFramingLines는 요약 줄이 쓸모 있는지 봅니다.
// "--- FAIL: TestX"는 이름만 반복해서 아무 정보가 없습니다.
func TestSummarizeSkipsFramingLines(t *testing.T) {
	body := "=== RUN   TestX\n--- FAIL: TestX (0.01s)\n    x_test.go:9: 진짜 이유\n"
	if got := summarize(body, "실패"); got != "x_test.go:9: 진짜 이유" {
		t.Errorf("summarize = %q", got)
	}
}

// TestSummarizeKeepsRealReasonAmongNotes는 도우미 메모에 진짜 이유가
// 묻히지 않는지 봅니다.
//
// 실제 출력으로 확인하다 걸린 문제입니다. 첫 줄만 집었더니 unktest가 남긴
// "페이지 열림"이 실패 사유로 걸리고 정작 "요소를 찾을 수 없음"은 사라졌습니다.
// 합성 이벤트로 만든 테스트는 로그 줄이 하나뿐이라 이걸 못 잡았습니다.
func TestSummarizeKeepsRealReasonAmongNotes(t *testing.T) {
	body := "=== RUN   TestBrowser\n" +
		"    unktest.go:216: 페이지 열림\n" +
		"    real_test.go:25: 요소를 찾을 수 없음\n" +
		"    unktest.go:372: 실패 증거: screen.png\n" +
		"--- FAIL: TestBrowser (31.30s)\n"

	got := summarize(body, "실패")
	if !strings.Contains(got, "요소를 찾을 수 없음") {
		t.Errorf("진짜 실패 이유가 요약에서 빠짐: %q", got)
	}
	if strings.Contains(got, "=== RUN") || strings.Contains(got, "--- FAIL") {
		t.Errorf("틀 줄이 요약에 섞임: %q", got)
	}
}

// TestSkipMessageSkipsFramingLines는 건너뜀 사유가 제대로 나오는지 봅니다.
// 실제 출력에서 "=== RUN ..."이 사유로 찍히던 문제입니다.
func TestSkipMessageSkipsFramingLines(t *testing.T) {
	in := stream(
		ev("run", "pkg/a", "TestS", "", 0),
		ev("output", "pkg/a", "TestS", "=== RUN   TestS\n", 0),
		ev("output", "pkg/a", "TestS", "    s_test.go:4: 환경 없음\n", 0),
		ev("output", "pkg/a", "TestS", "--- SKIP: TestS (0.00s)\n", 0),
		ev("skip", "pkg/a", "TestS", "", 0),
	)
	s := convert(t, in, Options{})
	msg := s.Suites[0].Cases[0].Skipped.Message
	if msg != "s_test.go:4: 환경 없음" {
		t.Errorf("건너뜀 사유 = %q, want 실제 사유만", msg)
	}
}
