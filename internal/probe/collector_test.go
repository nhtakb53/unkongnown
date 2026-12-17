package probe

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/internal/jsprobe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

// collectorHarness는 Collector를 실제 프로브 서버 위에 올려 띄웁니다.
type collectorHarness struct {
	col    *Collector
	url    string
	client *http.Client
}

func newCollectorHarness(t *testing.T, requireJS bool) *collectorHarness {
	t.Helper()

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}

	col := &Collector{Label: "test", RequireJS: requireJS}
	srv := &Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          col.Handler(),
		HandshakeTimeout: 5 * time.Second,
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	rt := &http2.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	t.Cleanup(rt.CloseIdleConnections)

	return &collectorHarness{
		col:    col,
		url:    "https://" + srv.BoundAddr().String(),
		client: &http.Client{Transport: rt, Timeout: 10 * time.Second},
	}
}

// loadPage는 계측 페이지를 받아 그 안에 박힌 토큰을 꺼냅니다.
func (h *collectorHarness) loadPage(t *testing.T) string {
	t.Helper()

	resp, err := h.client.Get(h.url + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(resp.Body)

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET / 상태 %d: %s", resp.StatusCode, body)
	}
	// 설정 JSON에 필드가 늘 수 있으므로 토큰 항목만 찾습니다.
	m := regexp.MustCompile(`"token":"([0-9a-f]+)"`).FindSubmatch(body)
	if m == nil {
		t.Fatalf("페이지에서 토큰을 찾지 못함")
	}
	return string(m[1])
}

// postResult는 브라우저가 하는 일을 흉내 내 결과를 전송합니다.
func (h *collectorHarness) postResult(t *testing.T, token string, probes map[string]any) *http.Response {
	t.Helper()

	body, err := json.Marshal(jsprobe.Submission{
		Token:  token,
		Result: jsprobe.Result{Probes: probes},
	})
	if err != nil {
		t.Fatalf("Marshal: %v", err)
	}
	resp, err := h.client.Post(h.url+"/collect", "application/json", strings.NewReader(string(body)))
	if err != nil {
		t.Fatalf("POST /collect: %v", err)
	}
	return resp
}

func TestCollectorJSFlow(t *testing.T) {
	h := newCollectorHarness(t, true)

	token := h.loadPage(t)

	// 페이지만 로드된 시점에는 아직 캡처가 완성되지 않아야 합니다.
	if _, err := h.col.WaitTimeout(150 * time.Millisecond); err == nil {
		t.Fatal("JS 결과 전에 캡처가 완성됨")
	}

	resp := h.postResult(t, token, map[string]any{
		"cdp.proto_proxy_trap": false,
		"navigator.webdriver":  false,
	})
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("POST 상태 %d", resp.StatusCode)
	}

	c, err := h.col.WaitTimeout(3 * time.Second)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if c.JS == nil {
		t.Fatal("JS 결과가 캡처에 붙지 않음")
	}
	if c.JS.Value("navigator.webdriver") != "false" {
		t.Errorf("navigator.webdriver = %q", c.JS.Value("navigator.webdriver"))
	}
	// 네트워크 지문은 GET 요청 쪽에서 와야 합니다.
	if c.HTTP.Method != "GET" || c.HTTP.Path != "/" {
		t.Errorf("캡처가 GET / 이 아님: %s %s", c.HTTP.Method, c.HTTP.Path)
	}
	if c.Network == nil || c.Network.JA4.JA4 == "" {
		t.Error("네트워크 지문이 비어 있음")
	}
	if c.Label != "test" {
		t.Errorf("Label = %q", c.Label)
	}
}

// TestCollectorNoJSFlow는 JS를 실행하지 않는 클라이언트를 위한 경로입니다.
// 페이지 로드만으로 캡처가 완성되어야 무한정 기다리지 않습니다.
func TestCollectorNoJSFlow(t *testing.T) {
	h := newCollectorHarness(t, false)

	resp, err := h.client.Get(h.url + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	c, err := h.col.WaitTimeout(3 * time.Second)
	if err != nil {
		t.Fatalf("Wait: %v", err)
	}
	if c.JS != nil {
		t.Errorf("JS를 실행하지 않는데 JS 결과가 있음: %+v", c.JS)
	}
	if c.Network.JA4.JA4 == "" {
		t.Error("네트워크 지문이 비어 있음")
	}
}

func TestCollectorRejectsUnknownToken(t *testing.T) {
	h := newCollectorHarness(t, true)

	resp := h.postResult(t, "0000000000000000", map[string]any{"x": 1})
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("상태 = %d, want 404", resp.StatusCode)
	}
}

// TestCollectorTokenIsSingleUse는 같은 토큰을 두 번 쓰지 못하는지 봅니다.
func TestCollectorTokenIsSingleUse(t *testing.T) {
	h := newCollectorHarness(t, true)
	token := h.loadPage(t)

	first := h.postResult(t, token, map[string]any{"x": 1})
	first.Body.Close()
	if first.StatusCode != http.StatusOK {
		t.Fatalf("첫 POST 상태 %d", first.StatusCode)
	}

	second := h.postResult(t, token, map[string]any{"x": 2})
	second.Body.Close()
	if second.StatusCode != http.StatusNotFound {
		t.Errorf("두 번째 POST 상태 = %d, want 404", second.StatusCode)
	}
}

// TestCollectorTokensDiffer는 페이지를 다시 열 때마다 새 토큰이 나오는지
// 확인합니다. 같으면 캐시된 페이지가 엉뚱한 캡처에 붙습니다.
func TestCollectorTokensDiffer(t *testing.T) {
	h := newCollectorHarness(t, true)
	if a, b := h.loadPage(t), h.loadPage(t); a == b {
		t.Errorf("토큰이 재사용됨: %s", a)
	}
}

// TestCollectorTimeoutDistinguishesCauses는 오류 메시지가 원인을 구분하는지
// 봅니다. "아무도 안 옴"과 "왔는데 JS가 안 옴"은 고칠 곳이 다릅니다.
func TestCollectorTimeoutDistinguishesCauses(t *testing.T) {
	h := newCollectorHarness(t, true)

	_, err := h.col.WaitTimeout(100 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "접속이 없었습니다") {
		t.Errorf("접속 없음 오류 = %v", err)
	}

	h.loadPage(t)
	_, err = h.col.WaitTimeout(100 * time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "JS 결과가 도착하지 않았습니다") {
		t.Errorf("JS 미도착 오류 = %v", err)
	}
}

func TestCollectorPageIsNotCached(t *testing.T) {
	h := newCollectorHarness(t, true)

	resp, err := h.client.Get(h.url + "/")
	if err != nil {
		t.Fatalf("GET /: %v", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	if got := resp.Header.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store (토큰이 매번 달라야 함)", got)
	}
}

func TestCollectorWaitRespectsContext(t *testing.T) {
	h := newCollectorHarness(t, true)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := h.col.Wait(ctx); err == nil {
		t.Error("취소된 컨텍스트인데 오류가 없음")
	}
}
