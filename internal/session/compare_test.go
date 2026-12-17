package session

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// cap은 판정용 캡처를 손으로 만듭니다.
func cap(label string, hits []Hit) *Capture {
	return &Capture{Label: label, Metrics: Analyze(hits), Hits: hits}
}

// walk는 이동 간격을 주면 그럴듯한 세션을 만듭니다.
// 이동마다 문서 하나와 하위 리소스 둘이 딸립니다.
func walk(gapsMS ...int) []Hit {
	var hits []Hit
	at := 0
	for i, gap := range gapsMS {
		at += gap
		p := "/p" + string(rune('0'+i))
		hits = append(hits,
			hit(at, 1, p, "document", "navigate"),
			hit(at+20, 1, "/s/app.css", "style", "no-cors"),
			hit(at+25, 1, "/s/app.js", "script", "no-cors"),
		)
	}
	return hits
}

func TestJudgeAcceptsWithinRange(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000, 900)),
		cap("사람2", walk(0, 1200, 1100)),
		cap("사람3", walk(0, 800, 1000)),
	}
	// 사람 범위 한가운데입니다.
	targets := []*Capture{cap("엔진1", walk(0, 1000, 1000))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if n := j.Outliers(); n != 0 {
		var b strings.Builder
		WriteJudgement(&b, j)
		t.Errorf("범위 안인데 %d개 벗어남\n%s", n, b.String())
	}
}

// TestJudgeCatchesTooSlow는 대상이 사람보다 확연히 느리면 잡는지 봅니다.
func TestJudgeCatchesTooSlow(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000, 900)),
		cap("사람2", walk(0, 1100, 1000)),
		cap("사람3", walk(0, 950, 1050)),
	}
	targets := []*Capture{cap("느림", walk(0, 20000, 20000))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if j.Outliers() == 0 {
		t.Error("20배 느린데 아무것도 안 걸림")
	}
	if !axisFailed(j, "이동 간 생각시간") {
		t.Error("생각시간이 안 걸림")
	}
}

// TestJudgeCatchesMissingSubresources는 하위 리소스를 안 받아가는 것을
// 잡는지 봅니다. 개수가 아니라 있고 없음의 문제입니다.
func TestJudgeCatchesMissingSubresources(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000)),
		cap("사람2", walk(0, 1100)),
	}
	// 문서만 받아가는 대상.
	targets := []*Capture{cap("스크립트", []Hit{
		hit(0, 1, "/p0", "document", "navigate"),
		hit(1000, 2, "/p1", "document", "navigate"),
	})}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	for _, kind := range []string{"종류: style", "종류: script"} {
		if !axisFailed(j, kind) {
			t.Errorf("%s가 안 걸림", kind)
		}
	}
}

// TestJudgeUsesMeanOfTargets는 대상 표본 여럿의 평균을 쓰는지 봅니다.
// 엔진 출력도 난수라 한 번만 떠서 판정하면 그때그때 답이 달라집니다.
func TestJudgeUsesMeanOfTargets(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000, 1000)),
		cap("사람2", walk(0, 1100, 1000)),
		cap("사람3", walk(0, 900, 1000)),
	}
	// 하나는 너무 빠르고 하나는 너무 느리지만 평균은 가운데입니다.
	targets := []*Capture{
		cap("빠름", walk(0, 300, 300)),
		cap("느림", walk(0, 1700, 1700)),
	}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	for _, a := range j.Axes {
		if a.Name == "이동 간 생각시간" {
			if a.Target < 900 || a.Target > 1100 {
				t.Errorf("평균이 아님: %v (300과 1700의 평균이어야 함)", a.Target)
			}
			return
		}
	}
	t.Error("생각시간 항목이 없음")
}

// TestJudgeWithOneHumanSampleDoesNotPretend는 표본이 하나뿐일 때
// 아는 척하지 않는지 봅니다.
//
// 표본 하나면 범위가 점이라 무엇을 넣어도 벗어납니다. 그렇게 판정하면
// 숫자는 나오지만 아무 의미가 없습니다.
func TestJudgeWithOneHumanSampleDoesNotPretend(t *testing.T) {
	humans := []*Capture{cap("사람1", walk(0, 1000, 1000))}
	targets := []*Capture{cap("엔진1", walk(0, 5000, 5000))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if n := j.Outliers(); n != 0 {
		t.Errorf("표본 하나로 %d개를 벗어났다고 판정함 — 근거가 없습니다", n)
	}

	var b strings.Builder
	WriteJudgement(&b, j)
	if !strings.Contains(b.String(), "믿기 어렵습니다") {
		t.Errorf("표본이 적다는 경고가 없음\n%s", b.String())
	}
}

// TestJudgeNeedsBothSides는 한쪽이 비면 오류를 내는지 봅니다.
func TestJudgeNeedsBothSides(t *testing.T) {
	ok := []*Capture{cap("x", walk(0, 1000))}
	if _, err := Judge(nil, ok); err == nil {
		t.Error("사람 표본이 없는데 통과")
	}
	if _, err := Judge(ok, nil); err == nil {
		t.Error("대상 표본이 없는데 통과")
	}
}

// TestRangeContainsAllowsSpread는 표준편차만큼 여유를 두는지 봅니다.
// 표본이 적으면 범위가 우연히 좁을 수 있습니다.
func TestRangeContainsAllowsSpread(t *testing.T) {
	r := summarizeRange([]float64{100, 110, 120})
	if r.StdDev == 0 {
		t.Fatal("표준편차가 0")
	}
	if !r.contains(120 + r.StdDev*0.9) {
		t.Error("편차 안쪽인데 벗어났다고 함")
	}
	if r.contains(120 + r.StdDev*2) {
		t.Error("편차 두 배 밖인데 안이라고 함")
	}

	// 표본 하나는 판정하지 않습니다.
	one := summarizeRange([]float64{100})
	if !one.contains(99999) {
		t.Error("표본 하나인데 판정함")
	}
}

func TestSummarizeRange(t *testing.T) {
	r := summarizeRange([]float64{10, 20, 30})
	if r.N != 3 || r.Min != 10 || r.Max != 30 || r.Mean != 20 {
		t.Errorf("범위 = %+v", r)
	}
	if r.StdDev != 10 {
		t.Errorf("표준편차 = %v, want 10", r.StdDev)
	}
	if got := summarizeRange(nil); got.N != 0 {
		t.Errorf("빈 입력 = %+v", got)
	}
}

// --- 표본 읽기 ---

func TestLoadSamplesReadsDirectory(t *testing.T) {
	dir := t.TempDir()
	// 파일 이름과 라벨의 순서를 일부러 반대로 둡니다.
	//
	// os.ReadDir는 이미 파일 이름 순으로 돌려주므로, 이름과 라벨이 같으면
	// 정렬을 빼도 테스트가 통과합니다. 우리가 고정하려는 것은 라벨 순서라
	// 둘이 어긋나야 확인이 됩니다.
	for name, label := range map[string]string{"a.json": "B둘째", "b.json": "A첫째"} {
		b, err := Save(cap(label, walk(0, 1000)))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	// JSON이 아닌 것과 하위 디렉터리는 무시해야 합니다.
	if err := os.WriteFile(filepath.Join(dir, "메모.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, "engine"), 0o755); err != nil {
		t.Fatal(err)
	}

	got, err := LoadSamples(dir)
	if err != nil {
		t.Fatalf("LoadSamples: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("표본 %d개, want 2", len(got))
	}
	// 라벨 순서로 고정돼야 합니다. 파일 이름 순이면 "B둘째"가 먼저 옵니다.
	if got[0].Label != "A첫째" || got[1].Label != "B둘째" {
		t.Errorf("순서 = %s, %s — 라벨 순이 아닙니다", got[0].Label, got[1].Label)
	}
}

func TestLoadSamplesFailsOnEmpty(t *testing.T) {
	if _, err := LoadSamples(t.TempDir()); err == nil {
		t.Error("빈 디렉터리인데 오류가 없음")
	}
	if _, err := LoadSamples(filepath.Join(t.TempDir(), "없음")); err == nil {
		t.Error("없는 디렉터리인데 오류가 없음")
	}
}

func TestLoadSamplesReportsBadFile(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "깨짐.json"), []byte("{엉망"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, err := LoadSamples(dir)
	if err == nil {
		t.Fatal("깨진 파일인데 오류가 없음")
	}
	if !strings.Contains(err.Error(), "깨짐.json") {
		t.Errorf("어느 파일인지 안 알려줌: %v", err)
	}
}

func axisFailed(j *Judgement, name string) bool {
	for _, a := range j.Axes {
		if a.Name == name {
			return !a.OK
		}
	}
	return false
}

// --- 원인을 아는 항목 ---

// TestNotedAxesAreNotCountedAsOutliers는 원인을 밝힌 항목을 벗어난
// 것으로 세지 않는지 봅니다.
//
// 무엇을 재는지 알고 나면 벗어난 것이 문제가 아닌 항목이 있습니다.
// 그것을 계속 벗어났다고 세면 판정이 늘 빨갛고 진짜 문제가 묻힙니다.
func TestNotedAxesAreNotCountedAsOutliers(t *testing.T) {
	// 사람은 항상 연결 1개, 대상은 3개 — 크게 벗어납니다.
	one := func(gaps ...int) []Hit {
		hits := walk(gaps...)
		for i := range hits {
			hits[i].ConnID = 1
		}
		return hits
	}
	many := func(gaps ...int) []Hit {
		hits := walk(gaps...)
		for i := range hits {
			hits[i].ConnID = i%3 + 1
		}
		return hits
	}

	humans := []*Capture{
		cap("사람1", one(0, 1000, 1000)),
		cap("사람2", one(0, 1100, 1000)),
		cap("사람3", one(0, 900, 1000)),
	}
	targets := []*Capture{cap("엔진", many(0, 1000, 1000))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}

	// 연결 수는 확실히 벗어나야 합니다.
	var connAxis *Axis
	for i := range j.Axes {
		if j.Axes[i].Name == "연결 수" {
			connAxis = &j.Axes[i]
		}
	}
	if connAxis == nil {
		t.Fatal("연결 수 항목이 없음")
	}
	if connAxis.OK {
		t.Fatalf("연결 수가 1 vs 3인데 범위 안이라고 함: %+v", connAxis.Human)
	}
	if connAxis.Note == "" {
		t.Error("연결 수에 원인 주석이 없음")
	}

	// 그런데 벗어난 것으로 세면 안 됩니다.
	if j.Outliers() != 0 {
		t.Errorf("벗어난 항목 %d개 — 원인을 아는 항목을 세고 있습니다", j.Outliers())
	}
	if j.Noted() == 0 {
		t.Error("주석 처리된 항목이 0개")
	}
}

// TestNotedAxesStillShowInReport는 주석 처리해도 보고서에서 사라지지
// 않는지 봅니다. 안 보이면 나중에 왜 그런지 다시 조사하게 됩니다.
func TestNotedAxesStillShowInReport(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000)),
		cap("사람2", walk(0, 1100)),
	}
	targets := []*Capture{cap("엔진", walk(0, 1050))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	var b strings.Builder
	WriteJudgement(&b, j)
	out := b.String()

	if !strings.Contains(out, "연결 수") {
		t.Error("연결 수 항목이 보고서에서 사라짐")
	}
}

// TestUnexplainedAxisStillCounts는 원인을 모르는 항목은 계속 세는지
// 봅니다. 주석을 남발하면 자가 아무것도 못 잡는 물건이 됩니다.
func TestUnexplainedAxisStillCounts(t *testing.T) {
	humans := []*Capture{
		cap("사람1", walk(0, 1000, 1000)),
		cap("사람2", walk(0, 1050, 1000)),
		cap("사람3", walk(0, 950, 1000)),
	}
	// 생각시간이 스무 배 — 주석이 없는 항목입니다.
	targets := []*Capture{cap("느림", walk(0, 20000, 20000))}

	j, err := Judge(humans, targets)
	if err != nil {
		t.Fatalf("Judge: %v", err)
	}
	if j.Outliers() == 0 {
		t.Error("원인을 모르는 항목이 크게 벗어났는데 0개로 셈")
	}
	if !axisFailed(j, "이동 간 생각시간") {
		t.Error("생각시간이 안 걸림")
	}
	for _, a := range j.Axes {
		if a.Name == "이동 간 생각시간" && a.Note != "" {
			t.Errorf("생각시간에 주석이 붙음: %q — 남발하면 안 됩니다", a.Note)
		}
	}
}
