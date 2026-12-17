// Package behavior는 행동 계측 표본을 모아 분포를 잡고, 대상 표본이 그
// 분포 안에 드는지 판정합니다.
//
// # 왜 임계값을 하드코딩하지 않는가
//
// "봇 평균 1520 px/s, 사람 427 px/s" 같은 논문 수치를 상수로 박고 싶어지지만
// 그러면 안 됩니다. 남의 기기, 남의 조작 습관에서 나온 숫자이기 때문입니다.
// 마우스냐 트랙패드냐만 달라도 궤적과 속도가 완전히 달라집니다.
//
// 그래서 판사는 사람이 직접 조작해 남긴 표본들입니다. "봇 같은가"가 아니라
// "이 사람이 조작했을 때와 얼마나 다른가"를 잽니다.
//
// # 왜 표본이 여러 개여야 하는가
//
// 사람 조작은 매번 다릅니다. 한 번만 뜨면 그 한 번이 빠른 편이었는지 느린
// 편이었는지 알 수 없습니다. 여러 번 떠야 범위와 편차가 생기고, 그제야
// 대상 값이 "범위 안"인지 "범위 밖"인지 말할 수 있습니다.
package behavior

import (
	"fmt"
	"math"
	"sort"

	"github.com/nhtakb53/unkongnown/internal/probe"
)

// Stat은 한 지표에 대한 사람 표본의 분포입니다.
type Stat struct {
	Metric string
	N      int

	Min    float64
	Max    float64
	Mean   float64
	StdDev float64
}

// Verdict는 대상 값이 사람 분포에 대해 어디쯤인지입니다.
type Verdict struct {
	Metric string
	Stat   Stat

	// Value는 대상 표본들의 평균입니다.
	Value float64
	// TargetN은 이 지표를 가진 대상 표본의 수입니다.
	TargetN int
	// Present는 대상 표본에 이 지표가 있었는지 여부입니다.
	// 예를 들어 마우스가 전혀 움직이지 않으면 궤적 지표 자체가 없습니다.
	Present bool

	// Sigma는 사람 평균에서 몇 표준편차 떨어져 있는지입니다.
	// 표본 편차가 0이면 무한대가 되므로 InfSigma로 표시합니다.
	Sigma     float64
	InfSigma  bool
	InRange   bool // 사람 표본의 최소~최대 안에 드는가
	Direction string
}

// Report는 전체 판정 결과입니다.
type Report struct {
	HumanSamples  int
	TargetSamples int
	Verdicts      []Verdict

	// MissingInTarget은 사람 표본에는 있는데 대상에는 없는 지표입니다.
	// 지표가 아예 없다는 것 자체가 가장 강한 신호입니다 — 마우스를 한 번도
	// 움직이지 않았다는 뜻이니까요.
	MissingInTarget []string
}

// Analyze는 사람 표본들로 분포를 잡고 대상 표본들을 판정합니다.
//
// 대상도 여러 개를 받는 이유는 사람 표본과 같습니다. 사람 조작이 매번
// 다르듯 우리 엔진의 출력도 난수라 매번 다릅니다. 실제로 같은 코드로
// 세 번 재서 범위 밖 지표가 9개, 15개, 14개로 나왔습니다. 한 번만 재고
// 그 값에 맞춰 조정하면 노이즈를 쫓게 됩니다.
func Analyze(humans []*probe.Capture, targets []*probe.Capture) (*Report, error) {
	if len(humans) == 0 {
		return nil, fmt.Errorf("behavior: 사람 표본이 없습니다")
	}
	if len(targets) == 0 {
		return nil, fmt.Errorf("behavior: 대상 표본이 없습니다")
	}
	for _, t := range targets {
		if t == nil || t.JS == nil {
			return nil, fmt.Errorf("behavior: 대상 표본에 측정값이 없습니다")
		}
	}

	// 사람 표본에 등장한 수치형 지표를 모읍니다.
	values := map[string][]float64{}
	for _, h := range humans {
		if h.JS == nil {
			continue
		}
		for k, v := range h.JS.Probes {
			f, ok := numeric(v)
			if !ok {
				continue
			}
			values[k] = append(values[k], f)
		}
	}

	metrics := make([]string, 0, len(values))
	for k := range values {
		metrics = append(metrics, k)
	}
	sort.Strings(metrics)

	rep := &Report{HumanSamples: len(humans), TargetSamples: len(targets)}
	for _, m := range metrics {
		st := describe(m, values[m])

		v := Verdict{Metric: m, Stat: st}

		// 대상 표본들의 평균을 씁니다. 지표가 없는 표본은 세지 않습니다.
		var sum float64
		var n int
		for _, t := range targets {
			f, ok := numeric(t.JS.Probes[m])
			if !ok {
				continue
			}
			sum += f
			n++
		}
		if n == 0 {
			rep.MissingInTarget = append(rep.MissingInTarget, m)
			rep.Verdicts = append(rep.Verdicts, v)
			continue
		}

		v.Present = true
		v.TargetN = n
		f := sum / float64(n)
		v.Value = f
		v.InRange = f >= st.Min && f <= st.Max
		switch {
		case st.StdDev > 0:
			v.Sigma = (f - st.Mean) / st.StdDev
		case f != st.Mean:
			// 사람 표본이 전부 같은 값인데 대상만 다릅니다.
			v.InfSigma = true
		}
		switch {
		case f < st.Min:
			v.Direction = "낮음"
		case f > st.Max:
			v.Direction = "높음"
		default:
			v.Direction = "범위 내"
		}
		rep.Verdicts = append(rep.Verdicts, v)
	}
	return rep, nil
}

// Outliers는 사람 범위를 벗어났거나 대상에 아예 없는 지표를 돌려줍니다.
func (r *Report) Outliers() []Verdict {
	var out []Verdict
	for _, v := range r.Verdicts {
		if !v.Present || !v.InRange {
			out = append(out, v)
		}
	}
	return out
}

// describe는 값 목록의 분포를 계산합니다.
func describe(metric string, vs []float64) Stat {
	st := Stat{Metric: metric, N: len(vs)}
	if len(vs) == 0 {
		return st
	}

	st.Min, st.Max = vs[0], vs[0]
	sum := 0.0
	for _, v := range vs {
		sum += v
		st.Min = math.Min(st.Min, v)
		st.Max = math.Max(st.Max, v)
	}
	st.Mean = sum / float64(len(vs))

	if len(vs) > 1 {
		sq := 0.0
		for _, v := range vs {
			d := v - st.Mean
			sq += d * d
		}
		// 표본 표준편차 (n-1). 모집단이 아니라 표본이므로.
		st.StdDev = math.Sqrt(sq / float64(len(vs)-1))
	}
	return st
}

// numeric은 JSON에서 온 값을 실수로 바꿉니다.
// JSON 숫자는 전부 float64로 들어오지만, 직접 만든 값은 int일 수 있습니다.
func numeric(v any) (float64, bool) {
	switch t := v.(type) {
	case float64:
		return t, true
	case float32:
		return float64(t), true
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	default:
		return 0, false
	}
}
