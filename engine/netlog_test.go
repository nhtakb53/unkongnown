package engine

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// netFixture는 여러 종류의 하위 리소스를 내주는 페이지입니다.
func netFixture(t *testing.T) string {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head>
<link rel="stylesheet" href="/a.css">
<script src="/a.js" defer></script>
</head><body><h1 id="t">그물</h1>
<img src="/a.png">
<script>fetch("/api/x");</script>
</body></html>`)
	})
	mux.HandleFunc("GET /a.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css")
		fmt.Fprint(w, "body{margin:0}")
	})
	mux.HandleFunc("GET /a.js", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/javascript")
		fmt.Fprint(w, "void 0;")
	})
	mux.HandleFunc("GET /a.png", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(onePixelPNG)
	})
	mux.HandleFunc("GET /api/x", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"ok":true}`)
	})
	mux.HandleFunc("GET /missing", func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "없음", http.StatusNotFound)
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// onePixelPNG는 1×1 투명 PNG입니다.
var onePixelPNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
	0x00, 0x00, 0x00, 0x0a, 'I', 'D', 'A', 'T',
	0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01,
	0x0d, 0x0a, 0x2d, 0xb4,
	0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
}

// TestWatchNetworkRecordsSubresources는 문서뿐 아니라 딸려 오는 것까지
// 기록하는지 봅니다. 서버 쪽 계측으로는 남의 사이트를 못 재기 때문에
// 이 경로가 필요합니다.
func TestWatchNetworkRecordsSubresources(t *testing.T) {
	s, ctx := newSession(t)
	url := netFixture(t)

	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	defer log.Stop()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	waitEntries(t, log, 5)

	sum := SummarizeNet(log.Entries())
	t.Logf("요청 %d · 연결 %d · 재사용 %d · 종류 %v",
		sum.Requests, sum.Connections, sum.Reused, sum.Types)

	for _, kind := range []string{"Document", "Stylesheet", "Script", "Image"} {
		if sum.Types[kind] == 0 {
			t.Errorf("%s가 기록되지 않음: %v", kind, sum.Types)
		}
	}
	// fetch는 Fetch 또는 XHR로 분류됩니다.
	if sum.Types["Fetch"]+sum.Types["XHR"] == 0 {
		t.Errorf("XHR/Fetch가 기록되지 않음: %v", sum.Types)
	}
	if sum.Requests < 5 {
		t.Errorf("요청 %d건 — 하위 리소스를 놓쳤습니다", sum.Requests)
	}
}

// TestWatchNetworkSeesConnectionReuse는 연결 재사용을 직접 볼 수 있는지
// 봅니다. 서버 쪽에서는 추측해야 했던 것입니다.
func TestWatchNetworkSeesConnectionReuse(t *testing.T) {
	s, ctx := newSession(t)
	url := netFixture(t)

	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	defer log.Stop()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	waitEntries(t, log, 5)

	sum := SummarizeNet(log.Entries())
	if sum.Connections == 0 {
		t.Fatal("연결을 하나도 못 봄 — connectionId가 안 채워졌습니다")
	}
	if sum.Reused == 0 {
		t.Errorf("재사용이 0건 — 같은 출처의 하위 리소스는 돌려써야 합니다 (연결 %d개)",
			sum.Connections)
	}
	if sum.ReqsPerConn <= 1 {
		t.Errorf("연결당 요청 %.1f — 재사용이 안 보입니다", sum.ReqsPerConn)
	}
}

// TestWatchNetworkRecordsFailures는 실패와 4xx를 놓치지 않는지 봅니다.
// 조용히 빠지면 차단당한 것을 못 알아챕니다.
func TestWatchNetworkRecordsFailures(t *testing.T) {
	s, ctx := newSession(t)
	url := netFixture(t)

	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	defer log.Stop()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("WaitFor: %v", err)
	}
	// 404를 하나 만듭니다.
	var ignored any
	_ = s.Eval(ctx, `fetch("/missing").catch(() => {})`, &ignored)
	waitFor(t, log, func(e NetEntry) bool { return e.Status == 404 })

	var found bool
	for _, e := range log.Entries() {
		if strings.HasSuffix(e.URL, "/missing") {
			found = true
			if e.Status != 404 {
				t.Errorf("/missing 상태 = %d, want 404", e.Status)
			}
		}
	}
	if !found {
		t.Error("404 요청이 기록되지 않음")
	}
	if got := SummarizeNet(log.Entries()).Statuses[404]; got != 1 {
		t.Errorf("404 집계 = %d, want 1", got)
	}
}

// TestWatchNetworkStopIsIdempotent는 두 번 멈춰도 안 터지는지 봅니다.
func TestWatchNetworkStopIsIdempotent(t *testing.T) {
	s, ctx := newSession(t)
	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	log.Stop()
	log.Stop()
}

// TestNetEntryHost는 서드파티를 가려낼 수 있는지 봅니다.
func TestNetEntryHost(t *testing.T) {
	tests := map[string]string{
		"https://example.com/a/b?q=1":  "example.com",
		"https://a.example.com:8443/x": "a.example.com:8443",
		"http://example.com":           "example.com",
		"https://example.com/#조각":      "example.com",
		"data:text/html,<h1>x</h1>":    "data:text",
	}
	for in, want := range tests {
		if got := (NetEntry{URL: in}).Host(); got != want {
			t.Errorf("Host(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSummarizeNetEmpty(t *testing.T) {
	s := SummarizeNet(nil)
	if s.Requests != 0 || s.Types == nil || s.Hosts == nil {
		t.Errorf("빈 입력에서 터지거나 nil 맵: %+v", s)
	}
}

// TestSummarizeNetExcludesCacheFromConnections는 캐시에서 나온 것을
// 연결 계산에 넣지 않는지 봅니다. 넣으면 연결당 요청 수가 부풀려집니다.
func TestSummarizeNetExcludesCacheFromConnections(t *testing.T) {
	base := time.Now()
	entries := []NetEntry{
		{At: base, ConnectionID: 1, Status: 200},
		{At: base.Add(time.Millisecond), ConnectionID: 1, Status: 200, ConnectionReused: true},
		{At: base.Add(2 * time.Millisecond), Status: 200, FromCache: true},
	}
	s := SummarizeNet(entries)
	if s.Connections != 1 {
		t.Errorf("연결 %d개, want 1", s.Connections)
	}
	if s.FromCache != 1 {
		t.Errorf("캐시 %d건, want 1", s.FromCache)
	}
	// 네트워크로 나간 둘만 세어야 합니다.
	if s.ReqsPerConn != 2 {
		t.Errorf("연결당 요청 %.1f, want 2 (캐시 제외)", s.ReqsPerConn)
	}
}

// waitEntries는 기록이 n건 이상 쌓일 때까지 기다립니다.
func waitEntries(t *testing.T, log *NetLog, n int) {
	t.Helper()
	waitFor(t, log, nil, n)
}

// waitFor는 조건을 만족할 때까지 기다립니다.
// pred가 nil이면 개수만 봅니다.
func waitFor(t *testing.T, log *NetLog, pred func(NetEntry) bool, min ...int) {
	t.Helper()
	want := 1
	if len(min) > 0 {
		want = min[0]
	}
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		entries := log.Entries()
		if pred == nil {
			if len(entries) >= want {
				return
			}
		} else {
			for _, e := range entries {
				if pred(e) {
					return
				}
			}
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("기다리던 요청이 오지 않음 (지금 %d건)", len(log.Entries()))
}
