package behavior

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nhtakb53/unkongnown/internal/golden"
	"github.com/nhtakb53/unkongnown/internal/probe"
)

// LoadSamples는 디렉터리에서 사람 표본들을 읽습니다.
//
// engine.json처럼 사람 표본이 아닌 파일은 exclude로 걸러냅니다.
// 조작이 완료되지 않은 표본(behavior.completed가 거짓)도 제외합니다 —
// 아무 조작 없이 상한 시간에 자동 전송된 것은 기준선이 될 수 없습니다.
func LoadSamples(dir string, exclude ...string) ([]*probe.Capture, []string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil, fmt.Errorf("behavior: 표본 디렉터리 읽기: %w", err)
	}

	skip := make(map[string]bool, len(exclude))
	for _, e := range exclude {
		skip[e] = true
	}

	var samples []*probe.Capture
	var names []string
	for _, ent := range entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".json") || skip[name] {
			continue
		}
		c, err := golden.Load(filepath.Join(dir, name))
		if err != nil {
			return nil, nil, err
		}
		if c.JS == nil || c.JS.Probes["behavior.completed"] != true {
			continue // 조작이 없었던 표본은 버립니다.
		}
		samples = append(samples, c)
		names = append(names, name)
	}

	sort.Strings(names)
	return samples, names, nil
}

// Write는 판정 결과를 사람이 읽을 형태로 출력합니다.
func (r *Report) Write(w io.Writer, showAll bool) {
	fmt.Fprintf(w, "\n  사람 표본 %d개 기준, 대상 표본 %d개의 평균으로 판정\n\n",
		r.HumanSamples, r.TargetSamples)

	if r.TargetSamples < 3 {
		fmt.Fprintf(w, "  ⚠ 대상 표본이 %d개뿐입니다. 엔진 출력도 난수라\n", r.TargetSamples)
		fmt.Fprintf(w, "    한 번만 재면 판정이 크게 흔들립니다.\n\n")
	}
	if r.HumanSamples < 3 {
		fmt.Fprintf(w, "  ⚠ 표본이 %d개뿐입니다. 사람 조작은 매번 달라서\n", r.HumanSamples)
		fmt.Fprintf(w, "    최소 3회는 떠야 범위가 의미를 갖습니다.\n\n")
	}

	// 지표가 아예 없는 경우를 먼저 보여줍니다. 가장 강한 신호입니다.
	if len(r.MissingInTarget) > 0 {
		fmt.Fprintf(w, "  ✗ 대상에 아예 없는 지표 %d개\n", len(r.MissingInTarget))
		fmt.Fprintf(w, "    (해당 동작을 한 번도 하지 않았다는 뜻입니다)\n")
		for _, m := range r.MissingInTarget {
			fmt.Fprintf(w, "      %s\n", m)
		}
		fmt.Fprintln(w)
	}

	fmt.Fprintf(w, "  %-30s %10s %22s %8s\n", "지표", "대상", "사람 범위", "판정")
	fmt.Fprintf(w, "  %s\n", strings.Repeat("─", 74))

	for _, v := range r.Verdicts {
		if !v.Present {
			continue // 위에서 이미 보여줬습니다.
		}
		if v.InRange && !showAll {
			continue
		}

		mark := "✓"
		if !v.InRange {
			mark = "✗ " + v.Direction
		}
		rng := fmt.Sprintf("%.1f ~ %.1f", v.Stat.Min, v.Stat.Max)

		fmt.Fprintf(w, "  %-30s %10.2f %22s %8s", v.Metric, v.Value, rng, mark)
		switch {
		case v.InfSigma:
			fmt.Fprint(w, "  (편차 0)")
		case !v.InRange && v.Stat.StdDev > 0:
			fmt.Fprintf(w, "  %+.1fσ", v.Sigma)
		}
		fmt.Fprintln(w)
	}

	out := r.Outliers()
	fmt.Fprintf(w, "\n  범위 밖 %d개 / 검사 %d개\n\n", len(out), len(r.Verdicts))

	if len(out) > 0 {
		fmt.Fprintf(w, "  이 값들은 \"봇이다\"를 뜻하지 않습니다. \"이 사람이 조작했을 때\n")
		fmt.Fprintf(w, "  관측된 범위 밖\"이라는 뜻입니다. 실제 판정은 안티봇 벤더의\n")
		fmt.Fprintf(w, "  비공개 모델이 하며, 그 임계값은 알 수 없습니다.\n\n")
	}
}
