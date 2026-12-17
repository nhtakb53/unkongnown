package enginea

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

// h1 지문 실측.
//
// h2 골든은 사람이 직접 연 Chrome에서 떴지만, h1 골든은 없습니다. 우리
// 프로브가 h2를 먼저 광고했기 때문입니다. Engine B는 진짜 Chrome을 몰고
// h2에서 골든과 일치하는 것이 검증돼 있으므로, h1에서도 자 노릇을 할 수
// 있습니다.

// newH1Probe는 http/1.1만 광고하는 프로브를 띄웁니다.
func newH1Probe(t *testing.T) (<-chan *probe.Capture, string) {
	t.Helper()

	cert, err := selfsign.Certificate("wk-probe.localhost", "localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}

	got := make(chan *probe.Capture, 8)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := probe.NewCapture(r, "h1"); err == nil {
			select {
			case got <- c:
			default:
			}
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!doctype html><html><body><h1 id="t">h1</h1></body></html>`))
	})

	srv := &probe.Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          h,
		HandshakeTimeout: 10 * time.Second,
		ALPN:             []string{"http/1.1"}, // h2를 광고하지 않습니다
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	_, port, _ := strings.Cut(srv.BoundAddr().String(), ":")
	return got, "https://wk-probe.localhost:" + port + "/"
}

// TestMeasureChromeHTTP1은 진짜 Chrome이 h1에서 무엇을 어떤 순서로
// 보내는지 잽니다.
func TestMeasureChromeHTTP1(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := engine.FindBrowser(); err != nil {
		t.Skipf("Chrome이 없어 건너뜁니다: %v", err)
	}

	got, url := newH1Probe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := engine.Open(ctx, engine.Options{
		Headless: true, IgnoreCertErrors: true,
		AcceptLanguage: "ko,en-US;q=0.9,en;q=0.8",
	})
	if err != nil {
		t.Fatalf("브라우저: %v", err)
	}
	defer s.Close()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	var c *probe.Capture
	select {
	case c = <-got:
	case <-time.After(20 * time.Second):
		t.Fatal("캡처가 오지 않음")
	}

	if c.HTTP.Proto != "HTTP/1.1" {
		t.Fatalf("프로토콜 = %s: h1으로 안 붙었습니다", c.HTTP.Proto)
	}
	if c.HTTP1 == nil {
		t.Fatal("h1 지문이 안 잡힘")
	}

	t.Logf("ALPN 강제 후 프로토콜: %s", c.HTTP.Proto)
	t.Logf("요약: %s", c.HTTP1.Fingerprint)
	t.Logf("대소문자 관례: %s", c.HTTP1.CasingOf())
	t.Log("헤더 순서:")
	for i, h := range c.HTTP1.HeaderOrder {
		t.Logf("   %2d. %s", i+1, h)
	}

	// 대조군은 프로브를 따로 띄웁니다. 같은 프로브를 쓰면 Chrome이 낸
	// 두 번째 요청(파비콘 등)을 대조군으로 착각합니다. 실제로 겪었습니다.
	got2, url2 := newH1Probe(t)

	tr := &http.Transport{
		TLSClientConfig:   &tls.Config{InsecureSkipVerify: true, NextProtos: []string{"http/1.1"}},
		ForceAttemptHTTP2: false,
	}
	defer tr.CloseIdleConnections()
	gc := &http.Client{Transport: tr, Timeout: 15 * time.Second}
	req, _ := http.NewRequestWithContext(ctx, "GET", url2, nil)
	req.Header.Set("User-Agent", "Go")
	req.Header.Set("Accept", "*/*")
	req.Header.Set("Accept-Language", "ko")
	resp, err := gc.Do(req)
	if err != nil {
		t.Logf("대조군 실패: %v", err)
		return
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	select {
	case gcap := <-got2:
		if gcap.HTTP1 != nil {
			t.Log("── Go 표준 (대조군) ──")
			t.Logf("   요약: %s", gcap.HTTP1.Fingerprint)
			t.Logf("   대소문자: %s", gcap.HTTP1.CasingOf())
			if gcap.HTTP1.Fingerprint == c.HTTP1.Fingerprint {
				t.Error("대조군이 Chrome과 같습니다. 자가 아무것도 구분하지 못합니다")
			}
		}
	case <-time.After(10 * time.Second):
		t.Log("대조군 캡처 없음")
	}
}

// TestEngineAMatchesChromeHTTP1은 h1에서 Chrome과 헤더 순서·대소문자가
// 같은지 봅니다.
//
// h1은 h2와 지문이 다릅니다. h2는 HPACK이 소문자로 강제하지만 h1은
// 대소문자가 그대로 나가고, Chrome은 sec-ch-ua 셋만 소문자로 섞어 씁니다.
func TestEngineAMatchesChromeHTTP1(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := engine.FindBrowser(); err != nil {
		t.Skipf("Chrome이 없어 건너뜁니다: %v", err)
	}

	// 진짜 Chrome
	chromeGot, chromeURL := newH1Probe(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()

	b, err := engine.Open(ctx, engine.Options{
		Headless: true, IgnoreCertErrors: true,
		AcceptLanguage: "ko,en-US;q=0.9,en;q=0.8",
	})
	if err != nil {
		t.Fatalf("브라우저: %v", err)
	}
	if err := b.Navigate(ctx, chromeURL); err != nil {
		b.Close()
		t.Fatalf("이동: %v", err)
	}
	var chrome *probe.Capture
	select {
	case chrome = <-chromeGot:
	case <-time.After(20 * time.Second):
		b.Close()
		t.Fatal("Chrome 캡처 없음")
	}
	b.Close()

	// Engine A
	oursGot, oursURL := newH1Probe(t)
	c := New(Options{InsecureSkipVerify: true, Timeout: 30 * time.Second})
	defer c.Close()

	resp, err := c.Get(ctx, oursURL)
	if err != nil {
		t.Fatalf("Engine A 요청: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	var ours *probe.Capture
	select {
	case ours = <-oursGot:
	case <-time.After(20 * time.Second):
		t.Fatal("Engine A 캡처 없음")
	}

	if ours.HTTP.Proto != "HTTP/1.1" {
		t.Fatalf("Engine A가 h1으로 안 붙음: %s", ours.HTTP.Proto)
	}
	if chrome.HTTP1 == nil || ours.HTTP1 == nil {
		t.Fatal("h1 지문이 안 잡힘")
	}

	t.Logf("Chrome  : %s", chrome.HTTP1.Fingerprint)
	t.Logf("Engine A: %s", ours.HTTP1.Fingerprint)

	if ours.HTTP1.Fingerprint != chrome.HTTP1.Fingerprint {
		t.Errorf("h1 지문 불일치\n  Chrome  : %v\n  Engine A: %v",
			chrome.HTTP1.HeaderOrder, ours.HTTP1.HeaderOrder)
	}
	if ours.HTTP1.CasingOf() != chrome.HTTP1.CasingOf() {
		t.Errorf("대소문자 관례: Chrome %q, Engine A %q",
			chrome.HTTP1.CasingOf(), ours.HTTP1.CasingOf())
	}
}
