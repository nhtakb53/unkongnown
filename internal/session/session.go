// Package session은 세션 축 계측입니다.
//
// # 왜 이 축이 따로 필요한가
//
// 0~4층 계측은 요청 *하나*의 지문을 봅니다. TLS는 어떻게 생겼는가, 헤더
// 순서는 어떤가, JS 전역에 뭐가 있는가. 그 축에서 우리 엔진은 진짜
// Chrome과 구분되지 않습니다.
//
// 그런데 어떤 사이트는 그 축으로 막지 않습니다. 요청 하나하나는
// 완벽해도 세션 전체의 모양이 사람과 다르면 걸립니다. 얼마나 빨리
// 넘어가는가, 연결을 돌려쓰는가, 페이지가 참조하는 것을 실제로
// 받아가는가, 다시 왔을 때 캐시를 쓰는가.
//
// 그 축에는 지금 자가 없습니다. 이 패키지가 자입니다. 무엇을 고칠지는
// 재고 나서 정합니다.
//
// # 판정은 하지 않습니다
//
// 임계값을 두지 않습니다. 사람 표본과 엔진 표본을 같은 방식으로 재서
// 나란히 놓을 뿐입니다. 무엇이 "너무 빠른가"는 대상 사이트마다 다르고,
// 우리가 정할 수 있는 값이 아닙니다.
package session

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"
)

// Hit는 서버가 받은 요청 하나입니다.
type Hit struct {
	// At은 요청이 도착한 시각입니다.
	At time.Time `json:"at"`
	// ConnID는 이 요청을 실어 나른 연결입니다.
	ConnID int `json:"conn_id"`
	// Method와 Path는 무엇을 받아갔는지입니다.
	Method string `json:"method"`
	Path   string `json:"path"`
	// Kind는 Sec-Fetch-Dest가 말하는 용도입니다
	// (document, style, script, image, font, empty...).
	Kind string `json:"kind"`
	// Mode는 Sec-Fetch-Mode입니다 (navigate, no-cors, cors...).
	Mode string `json:"mode"`
	// Conditional은 캐시 재검증 요청인지입니다
	// (If-None-Match 또는 If-Modified-Since를 보냈는가).
	Conditional bool `json:"conditional"`
	// Status는 응답 코드입니다.
	Status int `json:"status"`
}

// Recorder는 요청을 시간순으로 기록합니다.
//
// 동시 요청이 들어오므로 잠금이 필요합니다. HTTP/2에서 브라우저는 한
// 연결로 여러 요청을 동시에 보냅니다.
type Recorder struct {
	// Now를 바꾸면 시계를 갈아끼울 수 있습니다. 비우면 time.Now입니다.
	Now func() time.Time

	mu   sync.Mutex
	hits []Hit
}

func (r *Recorder) now() time.Time {
	if r.Now != nil {
		return r.Now()
	}
	return time.Now()
}

// ConnIDFunc는 요청에서 연결 일련번호를 꺼냅니다.
// probe 패키지에 의존하지 않으려고 주입받습니다.
type ConnIDFunc func(*http.Request) int

// Wrap은 핸들러를 감싸 오가는 요청을 기록합니다.
func (r *Recorder) Wrap(h http.Handler, connID ConnIDFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		// 도착 시각을 먼저 찍습니다. 핸들러가 오래 걸리면 간격이
		// 처리 시간만큼 왜곡됩니다. 우리가 재려는 것은 클라이언트가
		// 언제 보냈는가지 우리가 언제 답했는가가 아닙니다.
		hit := Hit{
			At:     r.now(),
			Method: req.Method,
			Path:   req.URL.Path,
			Kind:   req.Header.Get("Sec-Fetch-Dest"),
			Mode:   req.Header.Get("Sec-Fetch-Mode"),
			Conditional: req.Header.Get("If-None-Match") != "" ||
				req.Header.Get("If-Modified-Since") != "",
		}
		if connID != nil {
			hit.ConnID = connID(req)
		}

		sw := &statusWriter{ResponseWriter: w, status: http.StatusOK}
		h.ServeHTTP(sw, req)

		hit.Status = sw.status
		r.mu.Lock()
		r.hits = append(r.hits, hit)
		r.mu.Unlock()
	})
}

// statusWriter는 응답 코드를 엿봅니다.
type statusWriter struct {
	http.ResponseWriter
	status  int
	written bool
}

func (w *statusWriter) WriteHeader(code int) {
	if !w.written {
		w.status, w.written = code, true
	}
	w.ResponseWriter.WriteHeader(code)
}

func (w *statusWriter) Write(b []byte) (int, error) {
	w.written = true
	return w.ResponseWriter.Write(b)
}

// Flush는 http.Flusher를 통과시킵니다. 감싸면서 잃으면 스트리밍이 막힙니다.
func (w *statusWriter) Flush() {
	if f, ok := w.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Hits는 지금까지 기록한 요청을 시간순으로 돌려줍니다.
func (r *Recorder) Hits() []Hit {
	r.mu.Lock()
	defer r.mu.Unlock()

	out := append([]Hit(nil), r.hits...)
	// 동시 요청은 기록 순서가 도착 순서와 어긋날 수 있습니다.
	// 핸들러가 끝난 뒤에 append하기 때문입니다.
	sort.SliceStable(out, func(i, j int) bool { return out[i].At.Before(out[j].At) })
	return out
}

// Reset은 기록을 비웁니다.
func (r *Recorder) Reset() {
	r.mu.Lock()
	r.hits = nil
	r.mu.Unlock()
}

// Metrics는 세션 하나의 모양입니다.
//
// 모든 시간은 밀리초입니다. 판정은 없습니다. 사람 표본과 나란히 놓고
// 보는 것이 쓰임새입니다.
type Metrics struct {
	// Requests는 총 요청 수입니다.
	Requests int `json:"requests"`
	// DurationMS는 첫 요청부터 마지막 요청까지입니다.
	DurationMS float64 `json:"duration_ms"`

	// Connections는 쓰인 TLS 연결 수입니다.
	Connections int `json:"connections"`
	// ReqsPerConn은 연결당 평균 요청 수입니다. 재사용의 척도입니다.
	ReqsPerConn float64 `json:"reqs_per_conn"`

	// IntervalMS는 연속한 요청 사이 간격의 분포입니다.
	IntervalMS Stat `json:"interval_ms"`
	// BurstMax는 1초 창 안에 몰린 최대 요청 수입니다.
	BurstMax int `json:"burst_max"`

	// Navigations는 문서 요청(주소창이 바뀌는 이동) 수입니다.
	Navigations int `json:"navigations"`
	// ThinkMS는 이동과 이동 사이 간격입니다. 사람이 읽고 고민한 시간.
	ThinkMS Stat `json:"think_ms"`

	// Kinds는 Sec-Fetch-Dest별 요청 수입니다.
	// 문서만 받아가고 style·script·image가 0이면 브라우저가 아닙니다.
	Kinds map[string]int `json:"kinds"`

	// Conditional은 캐시 재검증 요청 수입니다.
	// 다시 방문했는데 0이면 캐시가 없는 브라우저, 곧 매번 새 프로필입니다.
	Conditional int `json:"conditional"`

	// Paths는 받아간 경로를 처음 등장 순서로 나열한 것입니다.
	// 순서 자체가 흐름의 지문입니다.
	Paths []string `json:"paths"`
}

// Stat은 분포 요약입니다.
type Stat struct {
	N    int     `json:"n"`
	Min  float64 `json:"min"`
	P50  float64 `json:"p50"`
	Mean float64 `json:"mean"`
	Max  float64 `json:"max"`
}

// Analyze는 기록에서 세션 모양을 계산합니다.
func Analyze(hits []Hit) Metrics {
	m := Metrics{Kinds: map[string]int{}}
	if len(hits) == 0 {
		return m
	}

	sorted := append([]Hit(nil), hits...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })

	m.Requests = len(sorted)
	m.DurationMS = ms(sorted[len(sorted)-1].At.Sub(sorted[0].At))

	conns := map[int]bool{}
	seenPath := map[string]bool{}
	var intervals, thinks []float64
	var lastNav time.Time

	for i, h := range sorted {
		conns[h.ConnID] = true

		kind := h.Kind
		if kind == "" {
			// Sec-Fetch-Dest가 없는 클라이언트도 셉니다. 없다는 사실
			// 자체가 신호이므로 조용히 버리면 안 됩니다.
			kind = "(없음)"
		}
		m.Kinds[kind]++

		if h.Conditional {
			m.Conditional++
		}
		if !seenPath[h.Path] {
			seenPath[h.Path] = true
			m.Paths = append(m.Paths, h.Path)
		}
		if i > 0 {
			intervals = append(intervals, ms(h.At.Sub(sorted[i-1].At)))
		}

		if isNavigation(h) {
			m.Navigations++
			if !lastNav.IsZero() {
				thinks = append(thinks, ms(h.At.Sub(lastNav)))
			}
			lastNav = h.At
		}
	}

	m.Connections = len(conns)
	if m.Connections > 0 {
		m.ReqsPerConn = round(float64(m.Requests) / float64(m.Connections))
	}
	m.IntervalMS = summarize(intervals)
	m.ThinkMS = summarize(thinks)
	m.BurstMax = maxInWindow(sorted, time.Second)

	return m
}

// isNavigation은 주소창이 바뀌는 이동인지 봅니다.
//
// Sec-Fetch-Mode를 먼저 봅니다. 그것이 없는 클라이언트(Go 표준
// 클라이언트 등)는 GET에 Accept가 HTML이면 이동으로 칩니다.
func isNavigation(h Hit) bool {
	if h.Mode != "" {
		return h.Mode == "navigate"
	}
	return h.Method == http.MethodGet && h.Kind == ""
}

// maxInWindow는 주어진 길이의 창 안에 최대 몇 건이 몰렸는지 셉니다.
// 정렬돼 있으므로 두 포인터로 한 번만 훑습니다.
func maxInWindow(sorted []Hit, window time.Duration) int {
	best, lo := 0, 0
	for hi := range sorted {
		for sorted[hi].At.Sub(sorted[lo].At) > window {
			lo++
		}
		if n := hi - lo + 1; n > best {
			best = n
		}
	}
	return best
}

func summarize(xs []float64) Stat {
	if len(xs) == 0 {
		return Stat{}
	}
	s := append([]float64(nil), xs...)
	sort.Float64s(s)

	var sum float64
	for _, x := range s {
		sum += x
	}
	return Stat{
		N:    len(s),
		Min:  round(s[0]),
		P50:  round(s[len(s)/2]),
		Mean: round(sum / float64(len(s))),
		Max:  round(s[len(s)-1]),
	}
}

func ms(d time.Duration) float64 { return round(float64(d) / float64(time.Millisecond)) }
func round(f float64) float64    { return float64(int64(f*100+0.5)) / 100 }

// Capture는 저장하는 단위입니다.
type Capture struct {
	Label   string  `json:"label"`
	Metrics Metrics `json:"metrics"`
	Hits    []Hit   `json:"hits"`
}

// Save는 캡처를 JSON으로 씁니다.
func Save(c *Capture) ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("session: 직렬화: %w", err)
	}
	return append(b, '\n'), nil
}

// Load는 저장된 캡처를 읽습니다.
func Load(b []byte) (*Capture, error) {
	var c Capture
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("session: 역직렬화: %w", err)
	}
	return &c, nil
}

// Report는 사람 표본과 대상 표본을 나란히 적습니다.
//
// 판정하지 않습니다. 숫자를 붙여 놓을 뿐이고, 무엇이 문제인지는 보는
// 사람이 정합니다. 임계값을 하드코딩하면 그 값이 곧 거짓말이 됩니다.
func Report(human, target *Capture) string {
	var b strings.Builder
	h, t := human.Metrics, target.Metrics

	fmt.Fprintf(&b, "세션 축 비교\n")
	fmt.Fprintf(&b, "  사람 : %s\n", human.Label)
	fmt.Fprintf(&b, "  대상 : %s\n\n", target.Label)

	fmt.Fprintf(&b, "%-22s %14s %14s   %s\n", "항목", "사람", "대상", "차이")
	fmt.Fprintf(&b, "%s\n", strings.Repeat("─", 72))

	row := func(name string, a, c float64, unit string) {
		fmt.Fprintf(&b, "%-22s %14s %14s   %s\n",
			name, num(a, unit), num(c, unit), ratio(a, c))
	}

	row("요청 수", float64(h.Requests), float64(t.Requests), "")
	row("총 소요", h.DurationMS, t.DurationMS, "ms")
	row("연결 수", float64(h.Connections), float64(t.Connections), "")
	row("연결당 요청", h.ReqsPerConn, t.ReqsPerConn, "")
	row("요청 간격 중앙값", h.IntervalMS.P50, t.IntervalMS.P50, "ms")
	row("요청 간격 최소", h.IntervalMS.Min, t.IntervalMS.Min, "ms")
	row("초당 최대 몰림", float64(h.BurstMax), float64(t.BurstMax), "")
	row("이동 수", float64(h.Navigations), float64(t.Navigations), "")
	row("이동 간 생각시간", h.ThinkMS.P50, t.ThinkMS.P50, "ms")
	row("조건부 요청", float64(h.Conditional), float64(t.Conditional), "")

	fmt.Fprintf(&b, "\n받아간 것의 종류 (Sec-Fetch-Dest)\n")
	for _, k := range unionKeys(h.Kinds, t.Kinds) {
		mark := "  "
		if (h.Kinds[k] > 0) != (t.Kinds[k] > 0) {
			mark = "→ " // 한쪽만 받아갔습니다. 가장 굵은 신호입니다.
		}
		fmt.Fprintf(&b, "%s%-20s %14d %14d\n", mark, k, h.Kinds[k], t.Kinds[k])
	}

	if d := pathDiff(h.Paths, t.Paths); d != "" {
		fmt.Fprintf(&b, "\n경로 차이\n%s", d)
	}
	return b.String()
}

func num(f float64, unit string) string {
	if f == float64(int64(f)) {
		return fmt.Sprintf("%d%s", int64(f), unit)
	}
	return fmt.Sprintf("%.1f%s", f, unit)
}

// ratio는 배수를 적습니다. 0으로 나누는 경우를 조용히 넘기지 않습니다.
func ratio(human, target float64) string {
	switch {
	case human == 0 && target == 0:
		return "-"
	case human == 0:
		return "사람 0"
	case target == 0:
		return "대상 0"
	}
	r := target / human
	switch {
	case r >= 1:
		return fmt.Sprintf("%.1f배 많음/느림", r)
	default:
		return fmt.Sprintf("%.1f배 적음/빠름", 1/r)
	}
}

func unionKeys(a, b map[string]int) []string {
	set := map[string]bool{}
	for k := range a {
		set[k] = true
	}
	for k := range b {
		set[k] = true
	}
	out := make([]string, 0, len(set))
	for k := range set {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// pathDiff는 한쪽만 받아간 경로를 적습니다.
func pathDiff(human, target []string) string {
	hs, ts := toSet(human), toSet(target)
	var b strings.Builder
	for _, p := range human {
		if !ts[p] {
			fmt.Fprintf(&b, "  사람만: %s\n", p)
		}
	}
	for _, p := range target {
		if !hs[p] {
			fmt.Fprintf(&b, "  대상만: %s\n", p)
		}
	}
	return b.String()
}

func toSet(xs []string) map[string]bool {
	m := make(map[string]bool, len(xs))
	for _, x := range xs {
		m[x] = true
	}
	return m
}
