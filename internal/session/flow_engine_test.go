package session_test

import (
	"context"
	"crypto/tls"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/navretry"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
	"github.com/nhtakb53/unkongnown/internal/session"
)

// 이 파일은 진짜 브라우저로 흐름을 밟습니다.
//
// 합성 Hit로 만든 단위 테스트는 계산이 맞는지만 봅니다. 자가 실제로
// 쓸모 있는지는 진짜 브라우저를 재봐야 압니다. 하위 리소스를 정말
// 받아가는지, 연결을 정말 돌려쓰는지는 우리가 정하는 게 아닙니다.

func newTLSFlow(t *testing.T) (*session.Flow, string) {
	t.Helper()

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}

	flow := session.NewFlow(nil)
	srv := &probe.Server{
		Addr: "127.0.0.1:0",
		Cert: cert,
		Handler: flow.Handler(func(r *http.Request) int {
			if n, ok := probe.NetworkFrom(r.Context()); ok {
				return n.ConnID
			}
			return 0
		}),
		HandshakeTimeout: 10 * time.Second,
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	return flow, "https://" + srv.BoundAddr().String() + "/"
}

func driveTestFlow(t *testing.T, ctx context.Context, url string) {
	t.Helper()

	s, err := engine.Open(ctx, engine.Options{Headless: true, IgnoreCertErrors: true})
	if err != nil {
		t.Fatalf("브라우저 기동: %v", err)
	}
	defer s.Close()

	steps := []struct {
		what string
		do   func() error
	}{
		{"이동", func() error { return navigate(t, s, ctx, url) }},
		{"항목 선택", func() error { return s.Click(ctx, "#pick") }},
		{"상세 대기", func() error { return s.WaitFor(ctx, "#next") }},
		{"신청하기", func() error { return s.Click(ctx, "#next") }},
		{"이름", func() error { return s.Fill(ctx, "#name", "홍길동") }},
		{"제출", func() error { return s.Click(ctx, "#submit") }},
		{"완료 대기", func() error { return s.WaitFor(ctx, "#done") }},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			t.Fatalf("%s: %v", st.what, err)
		}
	}
}

// TestEngineSessionLooksLikeABrowser는 우리 엔진의 세션이 브라우저
// 모양인지 실측합니다.
//
// 여기서 확인하는 것은 "사람 같은가"가 아니라 "브라우저인가"입니다.
// 하위 리소스를 받아가고, 연결을 돌려쓰고, 캐시를 재검증하는 것은
// 브라우저라면 당연히 하는 일입니다. 하나라도 빠지면 세션 축에서
// 즉시 걸립니다.
func TestEngineSessionLooksLikeABrowser(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	flow, url := newTLSFlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	driveTestFlow(t, ctx, url)

	if err := flow.Wait(ctx, 1500*time.Millisecond); err != nil {
		t.Fatalf("흐름 대기: %v", err)
	}
	m := session.Analyze(flow.Recorder().Hits())
	t.Logf("요청 %d · 연결 %d · 이동 %d · %.1f초 · 종류 %v",
		m.Requests, m.Connections, m.Navigations, m.DurationMS/1000, m.Kinds)

	// 하위 리소스를 실제로 받아가야 합니다. 이것이 없으면 브라우저가
	// 아닌 것이 한눈에 드러납니다.
	for _, kind := range []string{"document", "style", "script", "image"} {
		if m.Kinds[kind] == 0 {
			t.Errorf("%s를 하나도 안 받아감. 브라우저 모양이 아닙니다: %v", kind, m.Kinds)
		}
	}
	// XHR도 실제로 나가야 합니다(상세 페이지의 fetch).
	if m.Kinds["empty"] == 0 {
		t.Errorf("XHR이 안 나감. JS가 안 도는 것으로 보입니다: %v", m.Kinds)
	}
	// Sec-Fetch-Dest가 없는 요청이 있으면 브라우저가 아닌 무언가입니다.
	if n := m.Kinds["(없음)"]; n > 0 {
		t.Errorf("Sec-Fetch-Dest 없는 요청 %d건", n)
	}

	// 연결을 돌려써야 합니다. 요청마다 새로 맺으면 바로 티가 납니다.
	if m.ReqsPerConn < 2 {
		t.Errorf("연결당 요청 = %.1f: 연결을 안 돌려쓰고 있습니다 (연결 %d개)",
			m.ReqsPerConn, m.Connections)
	}

	// 같은 CSS를 다시 부를 때 조건부 요청이 나가야 합니다.
	if m.Conditional == 0 {
		t.Error("조건부 요청이 0건: 캐시를 전혀 안 쓰고 있습니다")
	}

	if m.Navigations < 4 {
		t.Errorf("이동 %d회: 흐름을 끝까지 안 밟았습니다", m.Navigations)
	}
}

// TestPlainClientIsDistinguishable은 자가 눈금이 있는지 확인합니다.
//
// 브라우저가 통과하는 것만 보면 자가 무엇이든 통과시키는 것인지 알 수
// 없습니다. 통과하면 안 되는 것이 실제로 걸리는지 봐야 합니다.
func TestPlainClientIsDistinguishable(t *testing.T) {
	flow, url := newTLSFlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	rt := &http2.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer rt.CloseIdleConnections()
	c := &http.Client{Transport: rt, Timeout: 10 * time.Second}

	base := url[:len(url)-1]
	for _, p := range []string{"/", "/item", "/form", "/done"} {
		req, _ := http.NewRequestWithContext(ctx, "GET", base+p, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", p, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	if err := flow.Wait(ctx, 0); err != nil {
		t.Fatalf("흐름 대기: %v", err)
	}
	m := session.Analyze(flow.Recorder().Hits())
	t.Logf("요청 %d · 연결 %d · 종류 %v", m.Requests, m.Connections, m.Kinds)

	// 브라우저 검사를 하나도 통과하면 안 됩니다. 통과한다면 그 검사가
	// 아무것도 안 재고 있다는 뜻입니다.
	for _, kind := range []string{"style", "script", "image", "empty"} {
		if m.Kinds[kind] > 0 {
			t.Errorf("표준 클라이언트가 %s를 받아감: 자가 이상합니다", kind)
		}
	}
	if m.Conditional > 0 {
		t.Errorf("표준 클라이언트가 조건부 요청을 보냄: %d", m.Conditional)
	}
	if m.Kinds["(없음)"] == 0 {
		t.Error("Sec-Fetch-Dest 없음이 안 잡힘: 자가 이 축을 못 봅니다")
	}
}

// TestThinkStretchesSessionPacing은 Think()가 세션 축에서 실제로
// 드러나는지 봅니다.
//
// 사람 흉내를 넣었는데 자가 그것을 못 보면, 넣었는지 뺐는지도 모르는
// 채로 개발하게 됩니다.
func TestThinkStretchesSessionPacing(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	run := func(think bool) (session.Metrics, []session.Hit, []engine.NetEntry) {
		flow, url := newTLSFlow(t)
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()

		s, err := engine.Open(ctx, engine.Options{Headless: true, IgnoreCertErrors: true})
		if err != nil {
			t.Fatalf("브라우저 기동: %v", err)
		}
		defer s.Close()

		net, err := s.WatchNetwork(ctx)
		if err != nil {
			t.Fatalf("네트워크 기록: %v", err)
		}
		defer net.Stop()

		pause := func() error {
			if !think {
				return nil
			}
			return s.Think(ctx)
		}
		for _, do := range []func() error{
			func() error { return navigate(t, s, ctx, url) },
			pause,
			func() error { return s.Click(ctx, "#pick") },
			func() error { return s.WaitFor(ctx, "#next") },
			pause,
			func() error { return s.Click(ctx, "#next") },
			pause,
			func() error { return s.Fill(ctx, "#name", "홍길동") },
			func() error { return s.Click(ctx, "#submit") },
			func() error { return s.WaitFor(ctx, "#done") },
		} {
			if err := do(); err != nil {
				t.Fatalf("조작 (think=%v): %v", think, err)
			}
		}
		if err := flow.Wait(ctx, 1200*time.Millisecond); err != nil {
			t.Fatalf("흐름 대기: %v", err)
		}
		hits := flow.Recorder().Hits()
		return session.Analyze(hits), hits, net.Entries()
	}

	with, withHits, withNet := run(true)
	without, withoutHits, withoutNet := run(false)
	t.Logf("Think 있음: 생각시간 %.0fms · 총 %.1f초 · 몰림 %d",
		with.ThinkMS.P50, with.DurationMS/1000, with.BurstMax)
	t.Logf("Think 없음: 생각시간 %.0fms · 총 %.1f초 · 몰림 %d",
		without.ThinkMS.P50, without.DurationMS/1000, without.BurstMax)

	if with.ThinkMS.P50 <= without.ThinkMS.P50 {
		t.Errorf("Think가 생각시간을 못 늘림: %.0fms vs %.0fms",
			with.ThinkMS.P50, without.ThinkMS.P50)
	}
	if with.DurationMS <= without.DurationMS {
		t.Errorf("Think가 총 소요를 못 늘림: %.0fms vs %.0fms",
			with.DurationMS, without.DurationMS)
	}
	// 받아가는 것은 같아야 합니다. 페이싱만 달라져야지 흐름이 바뀌면
	// 비교가 성립하지 않습니다.
	//
	// 경로마다 서버에 닿은 수를 견줍니다. 다만 Chrome이 기동 직후에 연결을
	// 갈아치우면 그때 오가던 하위 리소스가 서버에 닿지 못한 채 ERR_FAILED로
	// 끝납니다(macOS에서 327번 중 2번). 모자란 쪽 브라우저가 그 경로를 응답
	// 없이 잃었다고 기록했으면 그만큼은 설명된 것으로 봅니다.
	if gaps := unexplainedGaps(withHits, withNet, withoutHits, withoutNet); len(gaps) > 0 {
		t.Errorf("요청 수가 달라짐: %s. 페이싱 외의 것이 바뀌었습니다", strings.Join(gaps, ", "))
	}

	// 브라우저가 보낸 수는 판정에 쓰지 않습니다. CI의 리눅스에서 Think가 있는
	// 쪽만 19건이었고 서버에 닿은 수는 양쪽 다 16건이었습니다. 늘어난 것이
	// 무엇인지 알 때까지 기록만 남깁니다.
	if len(withNet) != len(withoutNet) {
		t.Logf("⚠ 브라우저가 보낸 수가 다름: Think 있음 %d건 %v, 없음 %d건 %v",
			len(withNet), sentByPath(withNet), len(withoutNet), sentByPath(withoutNet))
	}
}

// unexplainedGaps는 두 실행에서 서버에 닿은 수가 경로마다 같은지 봅니다.
//
// 모자란 쪽 브라우저가 그 경로의 요청을 응답 없이 잃었다고 기록했으면 그
// 수만큼은 설명된 것으로 봅니다. 설명되지 않는 차이만 돌려줍니다.
func unexplainedGaps(aHits []session.Hit, aNet []engine.NetEntry,
	bHits []session.Hit, bNet []engine.NetEntry) []string {
	a, b := hitsByPath(aHits), hitsByPath(bHits)
	lostA, lostB := lostByPath(aNet), lostByPath(bNet)

	paths := maps.Clone(a)
	maps.Copy(paths, b)

	var gaps []string
	for _, p := range slices.Sorted(maps.Keys(paths)) {
		d := a[p] - b[p]
		explained := d == 0 || (d < 0 && -d <= lostA[p]) || (d > 0 && d <= lostB[p])
		if !explained {
			gaps = append(gaps, fmt.Sprintf("%s %d vs %d", p, a[p], b[p]))
		}
	}
	return gaps
}

// hitsByPath는 서버에 닿은 요청을 메서드와 경로마다 셉니다.
func hitsByPath(hits []session.Hit) map[string]int {
	m := map[string]int{}
	for _, h := range hits {
		m[h.Method+" "+h.Path]++
	}
	return m
}

// lostByPath는 브라우저가 응답을 못 받고 끝낸 요청을 메서드와 경로마다 셉니다.
func lostByPath(entries []engine.NetEntry) map[string]int {
	m := map[string]int{}
	for _, e := range entries {
		if e.Failed != "" && e.Status == 0 {
			m[entryKey(e)]++
		}
	}
	return m
}

// sentByPath는 브라우저가 보낸 요청을 메서드와 경로마다 셉니다.
func sentByPath(entries []engine.NetEntry) map[string]int {
	m := map[string]int{}
	for _, e := range entries {
		m[entryKey(e)]++
	}
	return m
}

func entryKey(e engine.NetEntry) string {
	if u, err := url.Parse(e.URL); err == nil {
		return e.Method + " " + u.Path
	}
	return e.Method + " " + e.URL
}

func TestUnexplainedGaps(t *testing.T) {
	// 판정이 무엇을 봐주고 무엇을 잡는지 브라우저 없이 봅니다. 봐주는 쪽이
	// 넓어지면 흐름이 바뀌어도 통과합니다.
	hits := func(paths ...string) []session.Hit {
		var out []session.Hit
		for _, p := range paths {
			method, path, _ := strings.Cut(p, " ")
			out = append(out, session.Hit{Method: method, Path: path})
		}
		return out
	}
	lost := func(paths ...string) []engine.NetEntry {
		var out []engine.NetEntry
		for _, p := range paths {
			method, path, _ := strings.Cut(p, " ")
			out = append(out, engine.NetEntry{
				URL: "https://127.0.0.1:1" + path, Method: method, Failed: "net::ERR_FAILED",
			})
		}
		return out
	}
	full := []string{"GET /", "GET /s/app.css", "GET /s/app.js", "GET /item"}

	cases := []struct {
		name  string
		aHits []session.Hit
		aNet  []engine.NetEntry
		bHits []session.Hit
		bNet  []engine.NetEntry
		want  int
	}{
		{"같음", hits(full...), nil, hits(full...), nil, 0},
		{"macOS에서 잰 것: 잃은 하위 리소스", hits(full[0], full[1], full[3]), lost("GET /s/app.js"),
			hits(full...), nil, 0},
		{"리눅스에서 잰 것: 보낸 수만 다름", hits(full...), lost("GET /favicon.ico"), hits(full...), nil, 0},
		{"잃었다는 말이 없음", hits(full[0], full[1], full[3]), nil, hits(full...), nil, 1},
		{"다른 경로를 잃음", hits(full[0], full[1], full[3]), lost("GET /s/app.css"),
			hits(full...), nil, 1},
		{"많은 쪽이 잃음", hits(full...), lost("GET /item"), hits(full[0], full[1], full[2]), nil, 1},
		{"문서가 하나 더", hits(append(full, "GET /item")...), nil, hits(full...), nil, 1},
	}
	for _, c := range cases {
		if got := unexplainedGaps(c.aHits, c.aNet, c.bHits, c.bNet); len(got) != c.want {
			t.Errorf("%s: 설명되지 않는 차이 %v, want %d개", c.name, got, c.want)
		}
	}
}

// navigate는 우리 계측 서버로 이동합니다. 한 번 튀면 다시 겁니다.
//
// 러너에서 ERR_CONNECTION_CLOSED로 이 흐름이 죽었습니다. 상대가 우리가
// 방금 띄운 서버라 그 한 번은 기계 사정입니다. 다만 다시 걸었다는
// 사실은 남깁니다.
func navigate(t *testing.T, s *engine.Session, ctx context.Context, url string) error {
	t.Helper()
	return navretry.Do(
		func() error { return s.Navigate(ctx, url) },
		func(e error) { t.Logf("⚠ 계측 서버로 가는 이동이 한 번 튀어 다시 겁니다: %v", e) },
	)
}
