package session

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

var t0 = time.Date(2026, 8, 13, 10, 0, 0, 0, time.UTC)

// at은 t0로부터 밀리초 뒤 시각입니다.
func at(msec int) time.Time { return t0.Add(time.Duration(msec) * time.Millisecond) }

func hit(msec, conn int, path, kind, mode string) Hit {
	return Hit{At: at(msec), ConnID: conn, Method: "GET", Path: path,
		Kind: kind, Mode: mode, Status: 200}
}

// browserLike는 진짜 브라우저가 낼 법한 세션입니다.
// 문서 하나에 하위 리소스가 딸려 오고, 연결 하나를 돌려씁니다.
func browserLike() []Hit {
	return []Hit{
		hit(0, 1, "/", "document", "navigate"),
		hit(40, 1, "/s/app.css", "style", "no-cors"),
		hit(45, 1, "/s/app.js", "script", "no-cors"),
		hit(120, 1, "/s/pic.png", "image", "no-cors"),
		hit(3200, 1, "/page2", "document", "navigate"),
		hit(3260, 1, "/s/app.css", "style", "no-cors"),
	}
}

// scriptLike는 소박한 HTTP 클라이언트입니다.
// 문서만 받아가고 연결도 매번 새로 맺습니다.
func scriptLike() []Hit {
	return []Hit{
		{At: at(0), ConnID: 1, Method: "GET", Path: "/", Status: 200},
		{At: at(15), ConnID: 2, Method: "GET", Path: "/page2", Status: 200},
	}
}

func TestAnalyzeCountsBasics(t *testing.T) {
	m := Analyze(browserLike())

	if m.Requests != 6 {
		t.Errorf("요청 수 = %d, want 6", m.Requests)
	}
	if m.DurationMS != 3260 {
		t.Errorf("총 소요 = %v, want 3260", m.DurationMS)
	}
	if m.Connections != 1 {
		t.Errorf("연결 수 = %d, want 1", m.Connections)
	}
	if m.ReqsPerConn != 6 {
		t.Errorf("연결당 요청 = %v, want 6", m.ReqsPerConn)
	}
	if m.Navigations != 2 {
		t.Errorf("이동 수 = %d, want 2", m.Navigations)
	}
}

// TestAnalyzeSeparatesConnectionReuse는 연결 재사용이 드러나는지 봅니다.
// 이것이 세션 축의 굵은 신호 하나입니다.
func TestAnalyzeSeparatesConnectionReuse(t *testing.T) {
	browser := Analyze(browserLike())
	script := Analyze(scriptLike())

	if browser.ReqsPerConn <= script.ReqsPerConn {
		t.Errorf("연결 재사용이 구분 안 됨: 브라우저 %v vs 스크립트 %v",
			browser.ReqsPerConn, script.ReqsPerConn)
	}
}

// TestAnalyzeSurfacesMissingSubresources는 하위 리소스를 안 받아가는 것이
// 드러나는지 봅니다. 문서만 받아가는 클라이언트는 브라우저가 아닙니다.
func TestAnalyzeSurfacesMissingSubresources(t *testing.T) {
	browser := Analyze(browserLike())
	script := Analyze(scriptLike())

	for _, kind := range []string{"style", "script", "image"} {
		if browser.Kinds[kind] == 0 {
			t.Errorf("브라우저인데 %s가 0건", kind)
		}
		if script.Kinds[kind] != 0 {
			t.Errorf("스크립트인데 %s가 %d건", kind, script.Kinds[kind])
		}
	}
	// Sec-Fetch-Dest가 없다는 사실도 남아야 합니다.
	if script.Kinds["(없음)"] != 2 {
		t.Errorf("Sec-Fetch-Dest 없음이 안 세어짐: %v", script.Kinds)
	}
}

// TestAnalyzeThinkTimeIsBetweenNavigations는 생각시간이 이동 사이만
// 재는지 봅니다. 하위 리소스까지 섞으면 값이 의미를 잃습니다.
func TestAnalyzeThinkTimeIsBetweenNavigations(t *testing.T) {
	m := Analyze(browserLike())

	if m.ThinkMS.N != 1 {
		t.Fatalf("생각시간 표본 = %d, want 1 (이동 2회 사이)", m.ThinkMS.N)
	}
	if m.ThinkMS.P50 != 3200 {
		t.Errorf("생각시간 = %v, want 3200 (하위 리소스에 오염되면 안 됨)", m.ThinkMS.P50)
	}
}

func TestAnalyzeIntervals(t *testing.T) {
	m := Analyze(browserLike())

	// 간격: 40, 5, 75, 3080, 60
	if m.IntervalMS.N != 5 {
		t.Errorf("간격 표본 = %d, want 5", m.IntervalMS.N)
	}
	if m.IntervalMS.Min != 5 {
		t.Errorf("최소 간격 = %v, want 5", m.IntervalMS.Min)
	}
	if m.IntervalMS.Max != 3080 {
		t.Errorf("최대 간격 = %v, want 3080", m.IntervalMS.Max)
	}
}

// TestBurstMaxFindsTheDensestSecond는 1초 창을 훑는지 봅니다.
func TestBurstMaxFindsTheDensestSecond(t *testing.T) {
	// 0~120ms에 4건이 몰리고, 3200 이후에 2건.
	if got := Analyze(browserLike()).BurstMax; got != 4 {
		t.Errorf("초당 최대 몰림 = %d, want 4", got)
	}

	// 창 경계. 정확히 1000ms 떨어진 둘은 같은 창으로 봅니다(닫힌 구간).
	//
	// 표본을 셋 두면 이 경계를 못 잽니다. 어느 쪽으로 구현하든 답이 2로
	// 같아지기 때문입니다. 정확히 둘만 두어야 갈립니다.
	exact := []Hit{hit(0, 1, "/a", "", ""), hit(1000, 1, "/b", "", "")}
	if got := Analyze(exact).BurstMax; got != 2 {
		t.Errorf("정확히 1000ms 간격 = %d, want 2 (닫힌 구간)", got)
	}
	// 1ms만 넘어가면 다른 창입니다.
	past := []Hit{hit(0, 1, "/a", "", ""), hit(1001, 1, "/b", "", "")}
	if got := Analyze(past).BurstMax; got != 1 {
		t.Errorf("1001ms 간격 = %d, want 1", got)
	}
}

func TestAnalyzeEmpty(t *testing.T) {
	m := Analyze(nil)
	if m.Requests != 0 || m.Kinds == nil {
		t.Errorf("빈 입력에서 터지거나 nil 맵: %+v", m)
	}
}

// TestAnalyzeSortsByArrival은 기록 순서가 뒤섞여 있어도 도착 순서로
// 계산하는지 봅니다. HTTP/2에서는 동시 요청이 섞여 들어옵니다.
func TestAnalyzeSortsByArrival(t *testing.T) {
	shuffled := []Hit{
		hit(120, 1, "/c", "image", "no-cors"),
		hit(0, 1, "/a", "document", "navigate"),
		hit(40, 1, "/b", "style", "no-cors"),
	}
	m := Analyze(shuffled)

	if m.DurationMS != 120 {
		t.Errorf("총 소요 = %v, want 120", m.DurationMS)
	}
	// 음수 간격이 나오면 정렬이 안 된 것입니다.
	if m.IntervalMS.Min < 0 {
		t.Errorf("음수 간격 = %v — 도착순 정렬이 안 됨", m.IntervalMS.Min)
	}
	if strings.Join(m.Paths, ",") != "/a,/b,/c" {
		t.Errorf("경로 순서 = %v, want /a,/b,/c", m.Paths)
	}
}

// TestIsNavigationFallsBackWithoutSecFetch는 Sec-Fetch 헤더가 없는
// 클라이언트도 이동을 셀 수 있는지 봅니다.
func TestIsNavigationFallsBackWithoutSecFetch(t *testing.T) {
	if got := Analyze(scriptLike()).Navigations; got != 2 {
		t.Errorf("Sec-Fetch 없는 이동 수 = %d, want 2", got)
	}
	// 헤더가 있으면 그것을 믿어야 합니다.
	sub := []Hit{hit(0, 1, "/s/app.css", "style", "no-cors")}
	if got := Analyze(sub).Navigations; got != 0 {
		t.Errorf("하위 리소스를 이동으로 셈: %d", got)
	}
}

func TestAnalyzeCountsConditional(t *testing.T) {
	hits := []Hit{
		hit(0, 1, "/", "document", "navigate"),
		{At: at(100), ConnID: 1, Method: "GET", Path: "/s/app.css",
			Kind: "style", Mode: "no-cors", Conditional: true, Status: 304},
	}
	if got := Analyze(hits).Conditional; got != 1 {
		t.Errorf("조건부 요청 = %d, want 1", got)
	}
}

// --- Recorder ---

func TestRecorderCapturesRequests(t *testing.T) {
	var n int64
	rec := &Recorder{Now: func() time.Time {
		n++
		return at(int(n) * 10)
	}}

	mux := http.NewServeMux()
	mux.HandleFunc("/ok", func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("좋음"))
	})
	mux.HandleFunc("/missing", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "없음", http.StatusNotFound)
	})

	srv := httptest.NewServer(rec.Wrap(mux, func(*http.Request) int { return 7 }))
	defer srv.Close()

	req, _ := http.NewRequest("GET", srv.URL+"/ok", nil)
	req.Header.Set("Sec-Fetch-Dest", "document")
	req.Header.Set("Sec-Fetch-Mode", "navigate")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()

	resp2, err := http.Get(srv.URL + "/missing")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp2.Body.Close()

	hits := rec.Hits()
	if len(hits) != 2 {
		t.Fatalf("기록 %d건, want 2", len(hits))
	}
	if hits[0].Path != "/ok" || hits[0].Kind != "document" || hits[0].Status != 200 {
		t.Errorf("첫 기록 = %+v", hits[0])
	}
	if hits[1].Status != 404 {
		t.Errorf("404가 기록 안 됨: %+v", hits[1])
	}
	if hits[0].ConnID != 7 {
		t.Errorf("연결 번호 = %d, want 7", hits[0].ConnID)
	}
}

// TestRecorderStampsArrivalNotCompletion은 느린 핸들러가 간격을
// 왜곡하지 않는지 봅니다. 우리가 재려는 건 클라이언트가 언제 보냈는가지
// 우리가 언제 답했는가가 아닙니다.
func TestRecorderStampsArrivalNotCompletion(t *testing.T) {
	var mu sync.Mutex
	var stamps []time.Time
	rec := &Recorder{Now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		now := at(len(stamps) * 10)
		stamps = append(stamps, now)
		return now
	}}

	slow := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = w.Write([]byte("느림"))
	})
	srv := httptest.NewServer(rec.Wrap(slow, nil))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()

	hits := rec.Hits()
	if len(hits) != 1 {
		t.Fatalf("기록 %d건", len(hits))
	}
	// Now가 딱 한 번, 핸들러 전에 불려야 합니다.
	mu.Lock()
	defer mu.Unlock()
	if len(stamps) != 1 {
		t.Errorf("시계를 %d번 봄, want 1 (도착 시점에만)", len(stamps))
	}
}

// TestRecorderIsRaceFree는 동시 요청에서 안전한지 봅니다.
// HTTP/2에서 브라우저는 한 연결로 여러 요청을 동시에 보냅니다.
func TestRecorderIsRaceFree(t *testing.T) {
	rec := &Recorder{}
	srv := httptest.NewServer(rec.Wrap(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}),
		func(*http.Request) int { return 1 }))
	defer srv.Close()

	var wg sync.WaitGroup
	for range 30 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			resp, err := http.Get(srv.URL + "/")
			if err == nil {
				resp.Body.Close()
			}
		}()
	}
	wg.Wait()

	if got := len(rec.Hits()); got != 30 {
		t.Errorf("기록 %d건, want 30", got)
	}
}

// TestRecorderPassesThroughFlusher는 감싸면서 스트리밍을 잃지 않는지 봅니다.
func TestRecorderPassesThroughFlusher(t *testing.T) {
	// 결과를 채널로 받습니다. 평범한 변수에 쓰면 핸들러 고루틴과 테스트
	// 고루틴이 경합합니다 — Body.Close()는 핸들러가 끝났음을 보장하지
	// 않습니다. 실제로 -race가 잡았습니다.
	done := make(chan bool, 1)

	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f, ok := w.(http.Flusher)
		if !ok {
			done <- false
			return
		}
		_, _ = w.Write([]byte("일부"))
		f.Flush()
		done <- true
	})
	srv := httptest.NewServer((&Recorder{}).Wrap(h, nil))
	defer srv.Close()

	resp, err := http.Get(srv.URL + "/")
	if err != nil {
		t.Fatalf("GET: %v", err)
	}
	resp.Body.Close()

	select {
	case ok := <-done:
		if !ok {
			t.Error("Flusher를 잃음 — 감싸면서 스트리밍이 막힙니다")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("핸들러가 끝나지 않음")
	}
}

func TestRecorderReset(t *testing.T) {
	rec := &Recorder{}
	srv := httptest.NewServer(rec.Wrap(
		http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}), nil))
	defer srv.Close()

	resp, _ := http.Get(srv.URL + "/")
	resp.Body.Close()
	rec.Reset()
	if got := len(rec.Hits()); got != 0 {
		t.Errorf("Reset 후 %d건", got)
	}
}

// --- 저장·보고 ---

func TestSaveLoadRoundTrip(t *testing.T) {
	orig := &Capture{Label: "사람 01", Metrics: Analyze(browserLike()), Hits: browserLike()}

	b, err := Save(orig)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	back, err := Load(b)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if back.Label != orig.Label {
		t.Errorf("라벨 = %q", back.Label)
	}
	if back.Metrics.Requests != orig.Metrics.Requests {
		t.Errorf("요청 수 = %d", back.Metrics.Requests)
	}
	if back.Metrics.ThinkMS.P50 != orig.Metrics.ThinkMS.P50 {
		t.Errorf("생각시간 = %v", back.Metrics.ThinkMS.P50)
	}
	if len(back.Hits) != len(orig.Hits) {
		t.Errorf("기록 %d건", len(back.Hits))
	}
}

// TestReportSurfacesKindGap은 보고서가 가장 굵은 신호를 짚는지 봅니다.
func TestReportSurfacesKindGap(t *testing.T) {
	human := &Capture{Label: "사람", Metrics: Analyze(browserLike())}
	target := &Capture{Label: "스크립트", Metrics: Analyze(scriptLike())}

	out := Report(human, target)

	// 한쪽만 받아간 종류에는 화살표가 붙어야 합니다.
	for _, kind := range []string{"style", "script", "image"} {
		line := findLine(out, kind)
		if !strings.HasPrefix(line, "→") {
			t.Errorf("%s에 표시가 없음: %q", kind, line)
		}
	}
	if !strings.Contains(out, "/s/app.css") {
		t.Errorf("사람만 받아간 경로가 안 나옴\n%s", out)
	}
}

// TestReportHandlesZeroWithoutLying은 0으로 나눌 때 조용히 넘어가지
// 않는지 봅니다. "0배"나 "NaN"이 뜨면 보고서를 못 믿게 됩니다.
func TestReportHandlesZeroWithoutLying(t *testing.T) {
	empty := &Capture{Label: "빈", Metrics: Analyze(nil)}
	full := &Capture{Label: "찬", Metrics: Analyze(browserLike())}

	for _, out := range []string{Report(empty, full), Report(full, empty)} {
		if strings.Contains(out, "NaN") || strings.Contains(out, "Inf") {
			t.Errorf("보고서에 NaN/Inf가 나옴\n%s", out)
		}
	}
}

func findLine(s, want string) string {
	for _, l := range strings.Split(s, "\n") {
		if strings.Contains(l, want) {
			return strings.TrimSpace(l)
		}
	}
	return ""
}
