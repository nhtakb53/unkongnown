package session

import (
	"encoding/json"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// 여러 표본으로 판정하기.
//
// # 왜 한 표본으로는 안 되는가
//
// Report는 캡처 둘을 나란히 놓습니다. 무엇이 다른지 보기에는 좋지만
// 판정에는 못 씁니다. 사람이 페이지를 읽는 시간은 같은 사람이 같은
// 흐름을 밟아도 매번 다르고, 엔진 쪽도 난수라 매번 다릅니다.
//
// 그래서 사람 표본 여럿으로 범위를 잡고, 대상 표본 여럿의 평균이 그
// 범위 안에 드는지를 봅니다. 행동 계측(behavior)에서 쓴 방식과 같습니다.
//
// # 임계값을 두지 않습니다
//
// "생각시간 1초 미만이면 봇"처럼 값을 박아 두면 그 값이 곧 거짓말이
// 됩니다. 범위는 사람 표본이 정합니다. 표본이 둘뿐이면 범위가 좁아
// 거의 다 벗어나므로, 표본 수도 함께 적어 판단할 근거를 남깁니다.

// Range는 사람 표본에서 잡은 범위입니다.
type Range struct {
	N      int     `json:"n"`
	Min    float64 `json:"min"`
	Max    float64 `json:"max"`
	Mean   float64 `json:"mean"`
	StdDev float64 `json:"stddev"`
}

// contains는 값이 사람 범위 안인지 봅니다.
//
// 최소~최대만 보지 않습니다. 표본이 적으면 범위가 우연히 좁을 수
// 있어서, 표준편차만큼 여유를 둡니다. 표본이 하나면 범위가 점이라
// 판정 자체가 성립하지 않으므로 항상 참을 돌려줍니다.
func (r Range) contains(v float64) bool {
	if r.N <= 1 {
		return true
	}
	return v >= r.Min-r.StdDev && v <= r.Max+r.StdDev
}

// Axis는 항목 하나의 판정입니다.
type Axis struct {
	Name   string  `json:"name"`
	Unit   string  `json:"unit,omitempty"`
	Human  Range   `json:"human"`
	Target float64 `json:"target"`
	OK     bool    `json:"ok"`

	// Kind가 참이면 개수가 아니라 있고 없음이 중요한 항목입니다.
	// 하위 리소스를 아예 안 받아가는 것과 하나 덜 받아가는 것은 다릅니다.
	Kind bool `json:"kind,omitempty"`

	// Note가 있으면 그 항목을 그대로 읽으면 안 되는 이유입니다.
	// 벗어난 것으로 세지 않습니다.
	Note string `json:"note,omitempty"`
}

// Judgement는 세션 축 판정 결과입니다.
type Judgement struct {
	HumanLabels  []string `json:"human_labels"`
	TargetLabels []string `json:"target_labels"`
	Axes         []Axis   `json:"axes"`
}

// Outliers는 사람 범위를 벗어난 항목 수입니다.
//
// 주석이 붙은 항목은 세지 않습니다. 무엇을 재는지 알고 나면 벗어난 것이
// 문제가 아닌 항목이 있는데, 그것을 계속 벗어났다고 세면 판정이 늘
// 빨갛고 진짜 문제가 묻힙니다.
func (j *Judgement) Outliers() int {
	n := 0
	for _, a := range j.Axes {
		if !a.OK && a.Note == "" {
			n++
		}
	}
	return n
}

// Noted는 주석이 붙어 판정에서 제외한 항목 수입니다.
func (j *Judgement) Noted() int {
	n := 0
	for _, a := range j.Axes {
		if !a.OK && a.Note != "" {
			n++
		}
	}
	return n
}

// axisNotes는 벗어나도 문제가 아닌 항목과 그 이유입니다.
//
// 실측으로 원인을 밝힌 것만 넣습니다. "설명이 안 되니 넘어가자"로 쓰면
// 자가 아무것도 못 잡는 물건이 됩니다.
var axisNotes = map[string]string{
	"연결 수": "마우스가 링크에 닿으면 Chrome이 미리 연결합니다(실측). " +
		"봇 여부가 아니라 마우스를 쓰는지를 잽니다.",
	"연결당 요청": "연결 수로 나눈 값이라 위와 같은 원인입니다.",
	"초당 최대 몰림": "연결이 갈리면 하위 리소스 무리도 갈립니다. " +
		"연결 수와 같은 원인입니다.",
}

// axisValues는 캡처에서 판정할 값들을 뽑습니다.
//
// 여기 없는 것은 판정하지 않습니다. 경로 목록처럼 순서가 중요한 것은
// 숫자로 만들 수 없어 Report 쪽에서 봅니다.
func axisValues(m Metrics) map[string]float64 {
	return map[string]float64{
		"요청 수":      float64(m.Requests),
		"총 소요":      m.DurationMS,
		"연결 수":      float64(m.Connections),
		"연결당 요청":    m.ReqsPerConn,
		"요청 간격 중앙값": m.IntervalMS.P50,
		"초당 최대 몰림":  float64(m.BurstMax),
		"이동 수":      float64(m.Navigations),
		"이동 간 생각시간": m.ThinkMS.P50,
		"조건부 요청":    float64(m.Conditional),
	}
}

var axisUnits = map[string]string{
	"총 소요":      "ms",
	"요청 간격 중앙값": "ms",
	"이동 간 생각시간": "ms",
}

// axisOrder는 보고서에 나올 순서입니다. 맵은 순서가 없습니다.
var axisOrder = []string{
	"요청 수", "이동 수", "연결 수", "연결당 요청", "조건부 요청",
	"총 소요", "이동 간 생각시간", "요청 간격 중앙값", "초당 최대 몰림",
}

// Judge는 사람 표본으로 범위를 잡고 대상 표본을 판정합니다.
func Judge(humans, targets []*Capture) (*Judgement, error) {
	if len(humans) == 0 {
		return nil, fmt.Errorf("session: 사람 표본이 없습니다")
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("session: 대상 표본이 없습니다")
	}

	j := &Judgement{}
	for _, c := range humans {
		j.HumanLabels = append(j.HumanLabels, c.Label)
	}
	for _, c := range targets {
		j.TargetLabels = append(j.TargetLabels, c.Label)
	}

	for _, name := range axisOrder {
		human := rangeOf(humans, name)
		target := meanOf(targets, name)
		j.Axes = append(j.Axes, Axis{
			Name:   name,
			Unit:   axisUnits[name],
			Human:  human,
			Target: target,
			OK:     human.contains(target),
			Note:   axisNotes[name],
		})
	}

	// 종류별 개수는 따로 봅니다. 하나 덜 받아가는 것과 아예 안 받아가는
	// 것은 다른 문제라, 범위가 아니라 있고 없음으로 판정합니다.
	for _, kind := range kindUnion(humans, targets) {
		humanHas := anyHasKind(humans, kind)
		targetHas := anyHasKind(targets, kind)
		j.Axes = append(j.Axes, Axis{
			Name:   "종류: " + kind,
			Human:  Range{N: len(humans), Mean: boolToF(humanHas)},
			Target: boolToF(targetHas),
			OK:     humanHas == targetHas,
			Kind:   true,
		})
	}
	return j, nil
}

func boolToF(b bool) float64 {
	if b {
		return 1
	}
	return 0
}

func anyHasKind(cs []*Capture, kind string) bool {
	for _, c := range cs {
		if c.Metrics.Kinds[kind] > 0 {
			return true
		}
	}
	return false
}

func kindUnion(a, b []*Capture) []string {
	set := map[string]bool{}
	for _, cs := range [][]*Capture{a, b} {
		for _, c := range cs {
			for k := range c.Metrics.Kinds {
				set[k] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

func rangeOf(cs []*Capture, name string) Range {
	vals := make([]float64, 0, len(cs))
	for _, c := range cs {
		vals = append(vals, axisValues(c.Metrics)[name])
	}
	return summarizeRange(vals)
}

func meanOf(cs []*Capture, name string) float64 {
	var sum float64
	for _, c := range cs {
		sum += axisValues(c.Metrics)[name]
	}
	return round(sum / float64(len(cs)))
}

func summarizeRange(vals []float64) Range {
	if len(vals) == 0 {
		return Range{}
	}
	r := Range{N: len(vals), Min: vals[0], Max: vals[0]}
	var sum float64
	for _, v := range vals {
		sum += v
		r.Min = math.Min(r.Min, v)
		r.Max = math.Max(r.Max, v)
	}
	r.Mean = sum / float64(len(vals))

	if len(vals) > 1 {
		var sq float64
		for _, v := range vals {
			d := v - r.Mean
			sq += d * d
		}
		r.StdDev = math.Sqrt(sq / float64(len(vals)-1))
	}

	r.Min, r.Max = round(r.Min), round(r.Max)
	r.Mean, r.StdDev = round(r.Mean), round(r.StdDev)
	return r
}

// WriteJudgement는 판정을 사람이 읽을 표로 적습니다.
func WriteJudgement(b *strings.Builder, j *Judgement) {
	fmt.Fprintf(b, "세션 축 판정\n")
	fmt.Fprintf(b, "  사람 표본 %d개: %s\n", len(j.HumanLabels), strings.Join(j.HumanLabels, ", "))
	fmt.Fprintf(b, "  대상 표본 %d개: %s\n\n", len(j.TargetLabels), strings.Join(j.TargetLabels, ", "))

	if len(j.HumanLabels) < 3 {
		fmt.Fprintf(b, "  ⚠ 사람 표본이 %d개뿐입니다. 범위가 좁아 판정을 믿기 어렵습니다.\n\n",
			len(j.HumanLabels))
	}

	fmt.Fprintf(b, "%-18s %22s %12s\n", "항목", "사람 범위", "대상")
	fmt.Fprintf(b, "%s\n", strings.Repeat("─", 60))

	for _, a := range j.Axes {
		mark := " "
		if !a.OK {
			mark = "✗"
			if a.Note != "" {
				mark = "※"
			}
		}
		if a.Kind {
			fmt.Fprintf(b, "%s %-17s %22s %12s\n", mark, a.Name,
				yesNo(a.Human.Mean > 0), yesNo(a.Target > 0))
			continue
		}
		span := fmt.Sprintf("%s ~ %s", num(a.Human.Min, a.Unit), num(a.Human.Max, a.Unit))
		fmt.Fprintf(b, "%s %-17s %22s %12s\n", mark, a.Name, span, num(a.Target, a.Unit))
	}

	fmt.Fprintf(b, "\n범위를 벗어난 항목 %d개 / %d개\n", j.Outliers(), len(j.Axes))

	if j.Noted() > 0 {
		fmt.Fprintf(b, "\n※ 표시는 벗어났지만 원인을 아는 항목입니다. 세지 않았습니다.\n")
		for _, a := range j.Axes {
			if !a.OK && a.Note != "" {
				fmt.Fprintf(b, "   %s: %s\n", a.Name, a.Note)
			}
		}
	}
}

func yesNo(b bool) string {
	if b {
		return "받아감"
	}
	return "안 받아감"
}

// LoadSamples는 디렉터리의 캡처를 전부 읽습니다.
//
// 하위 디렉터리는 보지 않습니다. 사람 표본과 엔진 표본을 다른 폴더에
// 두기 때문입니다.
func LoadSamples(dir string) ([]*Capture, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, fmt.Errorf("session: 표본 디렉터리 읽기: %w", err)
	}

	var out []*Capture
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			return nil, err
		}
		c, err := Load(b)
		if err != nil {
			return nil, fmt.Errorf("session: %s: %w", e.Name(), err)
		}
		if c.Label == "" {
			c.Label = strings.TrimSuffix(e.Name(), ".json")
		}
		out = append(out, c)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("session: %s에 캡처가 없습니다", dir)
	}
	// 파일 이름 순으로 고정합니다. 디렉터리 순서는 보장되지 않습니다.
	sort.Slice(out, func(i, k int) bool { return out[i].Label < out[k].Label })
	return out, nil
}

// SaveJudgement는 판정을 JSON으로 남깁니다.
func SaveJudgement(j *Judgement) ([]byte, error) {
	b, err := json.MarshalIndent(j, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("session: 판정 직렬화: %w", err)
	}
	return append(b, '\n'), nil
}
