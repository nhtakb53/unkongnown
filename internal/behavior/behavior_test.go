package behavior

import (
	"bytes"
	"math"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nhtakb53/unkongnown/internal/golden"
	"github.com/nhtakb53/unkongnown/internal/jsprobe"
	"github.com/nhtakb53/unkongnown/internal/probe"
)

// 커밋된 실제 표본. 사람 조작 3회와 엔진 조작 1회입니다.
const (
	samplesDir  = "../../testdata/golden/behavior"
	engineDir   = samplesDir + "/engine"
	minExpected = 3
)

// sample은 주어진 지표를 담은 캡처를 만듭니다.
func sample(probes map[string]any) *probe.Capture {
	p := map[string]any{"behavior.completed": true}
	for k, v := range probes {
		p[k] = v
	}
	return &probe.Capture{JS: &jsprobe.Result{Probes: p}}
}

func TestAnalyzeComputesRange(t *testing.T) {
	humans := []*probe.Capture{
		sample(map[string]any{"m": 10.0}),
		sample(map[string]any{"m": 20.0}),
		sample(map[string]any{"m": 30.0}),
	}
	target := sample(map[string]any{"m": 20.0})

	rep, err := Analyze(humans, []*probe.Capture{target})
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}

	v := find(t, rep, "m")
	if v.Stat.Min != 10 || v.Stat.Max != 30 {
		t.Errorf("범위 = %.0f~%.0f, want 10~30", v.Stat.Min, v.Stat.Max)
	}
	if v.Stat.Mean != 20 {
		t.Errorf("평균 = %.1f, want 20", v.Stat.Mean)
	}
	// 표본 표준편차(n-1): sqrt(((10-20)²+(20-20)²+(30-20)²)/2) = 10
	if math.Abs(v.Stat.StdDev-10) > 1e-9 {
		t.Errorf("표준편차 = %.4f, want 10", v.Stat.StdDev)
	}
	if !v.InRange {
		t.Error("범위 안인데 밖으로 판정됨")
	}
}

func TestAnalyzeFlagsOutOfRange(t *testing.T) {
	humans := []*probe.Capture{
		sample(map[string]any{"m": 100.0}),
		sample(map[string]any{"m": 110.0}),
		sample(map[string]any{"m": 120.0}),
	}

	low := mustAnalyze(t, humans, sample(map[string]any{"m": 1.0}))
	v := find(t, low, "m")
	if v.InRange {
		t.Error("범위 밖인데 안으로 판정됨")
	}
	if v.Direction != "낮음" {
		t.Errorf("Direction = %q, want 낮음", v.Direction)
	}
	if v.Sigma > -5 {
		t.Errorf("Sigma = %.1f, 크게 벗어나야 함", v.Sigma)
	}

	high := mustAnalyze(t, humans, sample(map[string]any{"m": 999.0}))
	if find(t, high, "m").Direction != "높음" {
		t.Error("Direction이 높음이 아님")
	}
}

// TestAnalyzeDetectsMissingMetric은 대상에 지표가 아예 없는 경우를 잡는지
// 확인합니다. 마우스를 한 번도 안 움직이면 궤적 지표 자체가 생기지 않으므로,
// 이것이 가장 강한 신호입니다.
func TestAnalyzeDetectsMissingMetric(t *testing.T) {
	humans := []*probe.Capture{
		sample(map[string]any{"mouse.efficiency": 0.2}),
		sample(map[string]any{"mouse.efficiency": 0.3}),
	}
	target := sample(map[string]any{}) // 궤적 지표 없음

	rep := mustAnalyze(t, humans, target)
	if len(rep.MissingInTarget) != 1 || rep.MissingInTarget[0] != "mouse.efficiency" {
		t.Errorf("MissingInTarget = %v", rep.MissingInTarget)
	}
	if v := find(t, rep, "mouse.efficiency"); v.Present {
		t.Error("없는 지표가 Present로 표시됨")
	}
	if len(rep.Outliers()) != 1 {
		t.Errorf("없는 지표가 이상치로 잡히지 않음")
	}
}

// TestAnalyzeHandlesZeroVariance는 사람 표본이 전부 같은 값일 때
// 0으로 나누지 않는지 확인합니다.
func TestAnalyzeHandlesZeroVariance(t *testing.T) {
	humans := []*probe.Capture{
		sample(map[string]any{"m": 5.0}),
		sample(map[string]any{"m": 5.0}),
	}

	same := find(t, mustAnalyze(t, humans, sample(map[string]any{"m": 5.0})), "m")
	if !same.InRange || same.InfSigma {
		t.Errorf("같은 값인데 %+v", same)
	}

	diff := find(t, mustAnalyze(t, humans, sample(map[string]any{"m": 9.0})), "m")
	if !diff.InfSigma {
		t.Error("편차 0인데 다른 값이면 InfSigma여야 함")
	}
	if math.IsInf(diff.Sigma, 0) || math.IsNaN(diff.Sigma) {
		t.Errorf("Sigma가 Inf/NaN: %v", diff.Sigma)
	}
}

func TestAnalyzeRejectsEmptyInput(t *testing.T) {
	if _, err := Analyze(nil, []*probe.Capture{sample(nil)}); err == nil {
		t.Error("사람 표본이 없는데 오류가 없음")
	}
	if _, err := Analyze([]*probe.Capture{sample(nil)}, nil); err == nil {
		t.Error("대상 표본이 없는데 오류가 없음")
	}
	if _, err := Analyze([]*probe.Capture{sample(nil)},
		[]*probe.Capture{{}}); err == nil {
		t.Error("대상에 측정값이 없는데 오류가 없음")
	}
}

// TestLoadSamplesFiltersIncomplete는 조작 없이 자동 전송된 표본을
// 거르는지 확인합니다. 기준선을 오염시키면 안 됩니다.
func TestLoadSamplesFiltersIncomplete(t *testing.T) {
	dir := t.TempDir()

	good := sample(map[string]any{"m": 1.0})
	good.Label = "정상"
	if err := golden.Save(filepath.Join(dir, "good.json"), good); err != nil {
		t.Fatalf("Save: %v", err)
	}

	bad := &probe.Capture{JS: &jsprobe.Result{
		Probes: map[string]any{"behavior.completed": false, "m": 99.0},
	}}
	if err := golden.Save(filepath.Join(dir, "bad.json"), bad); err != nil {
		t.Fatalf("Save: %v", err)
	}

	got, names, err := LoadSamples(dir)
	if err != nil {
		t.Fatalf("LoadSamples: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("표본 %d개, want 1 (미완 표본이 섞임)", len(got))
	}
	if len(names) != 1 || names[0] != "good.json" {
		t.Errorf("names = %v", names)
	}
}

func TestLoadSamplesHonorsExclude(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"a.json", "b.json", "engine.json"} {
		if err := golden.Save(filepath.Join(dir, n), sample(map[string]any{"m": 1.0})); err != nil {
			t.Fatalf("Save: %v", err)
		}
	}

	got, names, err := LoadSamples(dir, "engine.json")
	if err != nil {
		t.Fatalf("LoadSamples: %v", err)
	}
	if len(got) != 2 {
		t.Errorf("표본 %d개, want 2", len(got))
	}
	for _, n := range names {
		if n == "engine.json" {
			t.Error("제외 대상이 포함됨 — 대상이 자기 자신을 기준으로 삼게 됨")
		}
	}
}

func TestReportWriteMentionsLimits(t *testing.T) {
	humans := []*probe.Capture{
		sample(map[string]any{"m": 100.0}),
		sample(map[string]any{"m": 110.0}),
		sample(map[string]any{"m": 120.0}),
	}
	rep := mustAnalyze(t, humans, sample(map[string]any{"m": 1.0}))

	var b bytes.Buffer
	rep.Write(&b, false)
	out := b.String()

	// 출력이 결과를 과장하지 않는지 확인합니다.
	if !strings.Contains(out, "봇이다") || !strings.Contains(out, "임계값은 알 수 없") {
		t.Errorf("한계 설명이 빠짐:\n%s", out)
	}
	if !strings.Contains(out, "범위 밖 1개") {
		t.Errorf("이상치 수가 없음:\n%s", out)
	}
}

func TestReportWarnsOnTooFewSamples(t *testing.T) {
	humans := []*probe.Capture{sample(map[string]any{"m": 1.0})}
	rep := mustAnalyze(t, humans, sample(map[string]any{"m": 1.0}))

	var b bytes.Buffer
	rep.Write(&b, false)
	if !strings.Contains(b.String(), "최소 3회") {
		t.Errorf("표본 부족 경고가 없음:\n%s", b.String())
	}
}

// TestCommittedSamplesShowEngineGap은 커밋된 실제 표본으로 판정이
// 동작하는지, 그리고 현재 엔진이 실제로 사람 범위를 벗어나는지 확인합니다.
//
// 이 테스트가 통과한다는 것은 "엔진이 아직 사람처럼 조작하지 않는다"가
// 사실로 남아 있다는 뜻입니다. 나중에 궤적·타이밍을 구현하면 이 테스트를
// 뒤집게 됩니다.
func TestCommittedSamplesShowEngineGap(t *testing.T) {
	humans, names, err := LoadSamples(samplesDir)
	if err != nil {
		t.Skipf("표본을 읽을 수 없어 건너뜁니다: %v", err)
	}
	if len(humans) < minExpected {
		t.Skipf("사람 표본이 %d개뿐입니다 (최소 %d)", len(humans), minExpected)
	}

	targets, _, err := LoadSamples(engineDir)
	if err != nil || len(targets) == 0 {
		t.Skipf("엔진 표본을 읽을 수 없어 건너뜁니다: %v", err)
	}

	rep := mustAnalyze(t, humans, targets...)
	out := rep.Outliers()

	if len(out) == 0 {
		t.Error("엔진이 모든 지표에서 사람 범위 안에 듦 — " +
			"궤적·타이밍을 구현했다면 이 테스트를 갱신하세요")
	}

	// 궤적 생성을 구현했으므로 마우스 지표가 존재해야 합니다.
	for _, m := range rep.MissingInTarget {
		if strings.HasPrefix(m, "mouse.") {
			t.Errorf("마우스 지표 %s가 없음 — 궤적 생성이 동작하지 않음", m)
		}
	}

	t.Logf("사람 표본 %d개: %s", len(humans), strings.Join(names, ", "))
	t.Logf("범위 밖 %d개 / 검사 %d개", len(out), len(rep.Verdicts))
	for _, v := range out {
		if !v.Present {
			t.Logf("  %-28s 대상에 없음", v.Metric)
			continue
		}
		t.Logf("  %-28s %8.2f  (사람 %.1f~%.1f)",
			v.Metric, v.Value, v.Stat.Min, v.Stat.Max)
	}
}

func mustAnalyze(t *testing.T, humans []*probe.Capture, targets ...*probe.Capture) *Report {
	t.Helper()
	rep, err := Analyze(humans, targets)
	if err != nil {
		t.Fatalf("Analyze: %v", err)
	}
	return rep
}

func find(t *testing.T, r *Report, metric string) Verdict {
	t.Helper()
	for _, v := range r.Verdicts {
		if v.Metric == metric {
			return v
		}
	}
	t.Fatalf("지표 %q를 찾을 수 없음", metric)
	return Verdict{}
}
