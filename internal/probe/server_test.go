package probe

import (
	"crypto/tls"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

// harness는 프로브 서버를 임의 포트로 띄우고, 들어온 캡처를 채널로 흘려보냅니다.
// 테스트가 끝나면 서버를 닫습니다.
// observed는 한 번의 요청에서 관찰한 것들입니다.
// reqTLS는 http.Request.TLS가 채워졌는지 여부로, 2차 도청 래퍼가
// ConnectionState를 가리지 않았는지 확인하는 데 씁니다.
type observed struct {
	capture *Capture
	reqTLS  bool
}

type harness struct {
	srv      *Server
	url      string
	captures chan observed
}

func newHarness(t *testing.T) *harness {
	t.Helper()

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서 생성: %v", err)
	}

	h := &harness{captures: make(chan observed, 8)}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		c, err := NewCapture(r, "test")
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		select {
		case h.captures <- observed{capture: c, reqTLS: r.TLS != nil}:
		default:
		}
		_, _ = io.WriteString(w, "ok")
	})

	h.srv = &Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          mux,
		HandshakeTimeout: 5 * time.Second,
	}
	if err := h.srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = h.srv.Serve() }()
	t.Cleanup(func() { _ = h.srv.Close() })

	h.url = "https://" + h.srv.BoundAddr().String() + "/"
	return h
}

// get은 지정한 ALPN 목록으로 한 번 요청하고, 서버가 조립한 캡처를 돌려줍니다.
func (h *harness) get(t *testing.T, alpn ...string) *Capture {
	t.Helper()
	return h.observe(t, alpn...).capture
}

// observe는 get과 같지만 요청 시점의 관찰값 전체를 돌려줍니다.
func (h *harness) observe(t *testing.T, alpn ...string) observed {
	t.Helper()

	tlsCfg := &tls.Config{InsecureSkipVerify: true, NextProtos: alpn}

	var rt http.RoundTripper
	if len(alpn) == 1 && alpn[0] == "http/1.1" {
		rt = &http.Transport{TLSClientConfig: tlsCfg}
	} else {
		rt = &http2.Transport{TLSClientConfig: tlsCfg}
	}

	// 요청이 끝나면 유휴 연결을 정리합니다. HTTP/2 전송은 연결을 풀에 두고
	// 재사용하므로, 놔두면 테스트가 끝나도 서버 쪽 연결이 살아 있습니다.
	if closer, ok := rt.(interface{ CloseIdleConnections() }); ok {
		defer closer.CloseIdleConnections()
	}

	resp, err := (&http.Client{Transport: rt, Timeout: 10 * time.Second}).Get(h.url)
	if err != nil {
		t.Fatalf("GET %s: %v", h.url, err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)

	select {
	case o := <-h.captures:
		return o
	case <-time.After(5 * time.Second):
		t.Fatal("캡처가 도착하지 않음")
		return observed{}
	}
}

func TestServerCapturesHTTP2(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "h2")

	if c.Network == nil {
		t.Fatal("Network가 비어 있음")
	}
	if c.Network.ALPN != "h2" {
		t.Errorf("협상된 ALPN = %q, want h2", c.Network.ALPN)
	}
	if c.HTTP.Proto != "HTTP/2.0" {
		t.Errorf("HTTP proto = %q, want HTTP/2.0", c.HTTP.Proto)
	}
	if !strings.HasPrefix(c.Network.JA4.JA4, "t13") {
		t.Errorf("JA4는 t13으로 시작해야 함: %q", c.Network.JA4.JA4)
	}
	if c.Network.JA4.JA4R == "" {
		t.Error("JA4_r이 비어 있음")
	}
	if c.CapturedAt.IsZero() {
		t.Error("CapturedAt이 설정되지 않음")
	}
}

// TestServerCapturesHTTP2Fingerprint는 TLS 종단 이후의 2차 도청이 동작해서
// HTTP/2 프레임 지문까지 수집되는지 확인합니다.
func TestServerCapturesHTTP2Fingerprint(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "h2")

	if c.HTTP2 == nil {
		t.Fatal("HTTP/2 지문이 수집되지 않음 — 2차 도청이 동작하지 않았을 수 있음")
	}
	if len(c.HTTP2.Settings) == 0 {
		t.Error("SETTINGS가 비어 있음")
	}
	if len(c.HTTP2.PseudoHeaderOrder) != 4 {
		t.Errorf("의사헤더 %d개, want 4: %v",
			len(c.HTTP2.PseudoHeaderOrder), c.HTTP2.PseudoHeaderOrder)
	}
	// 축약 지문은 4구획(SETTINGS|WINDOW|PRIORITY|의사헤더)입니다.
	if got := len(strings.Split(c.HTTP2.Akamai, "|")); got != 4 {
		t.Errorf("Akamai 지문이 %d구획: %q", got, c.HTTP2.Akamai)
	}
	// 전송 순서는 h2 프레임에서만 얻을 수 있으므로 여기서 채워져야 합니다.
	if len(c.HTTP.HeaderOrder) == 0 {
		t.Error("HTTP.HeaderOrder가 비어 있음")
	}
}

// TestServerHTTP1HasNoH2Fingerprint는 HTTP/1.1 연결에서 HTTP2가 비어 있는지
// 확인합니다. 없는 데이터를 지어내지 않아야 diff가 정직해집니다.
func TestServerHTTP1HasNoH2Fingerprint(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "http/1.1")

	if c.HTTP2 != nil {
		t.Errorf("HTTP/1.1인데 HTTP/2 지문이 있음: %+v", c.HTTP2)
	}
	// h1에서도 순서를 압니다. 예전에는 몰랐는데, h1 사이트의 지문을
	// 재려고 평문 요청을 도청하도록 바꿨습니다.
	if c.HTTP1 == nil {
		t.Fatal("HTTP/1.1인데 h1 지문이 없음")
	}
	if len(c.HTTP.HeaderOrder) == 0 {
		t.Error("h1 헤더 순서가 비어 있음")
	}
	if c.HTTP1.Method != "GET" || c.HTTP1.Version != "HTTP/1.1" {
		t.Errorf("요청 줄 = %+v", c.HTTP1)
	}
}

// TestServerHTTP2HasNoH1Fingerprint는 반대쪽도 봅니다.
// h2 연결에 h1 지문이 붙으면 평문 파서가 프레임을 잘못 읽은 것입니다.
func TestServerHTTP2HasNoH1Fingerprint(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "h2")

	if c.HTTP1 != nil {
		t.Errorf("HTTP/2인데 h1 지문이 있음: %+v", c.HTTP1)
	}
	if c.HTTP2 == nil {
		t.Error("HTTP/2 지문이 없음")
	}
}

// TestServerPreservesTLSState는 2차 도청 래퍼(tlsTap)가 ConnectionState를
// 가려버리지 않는지 확인합니다.
//
// tap.Conn은 net.Conn 인터페이스를 임베드하므로 tls.Conn의 구체 메서드가
// 승격되지 않습니다. tlsTap이 그 메서드를 다시 노출하지 않으면 http2.Server가
// 연결을 평문으로 인식해 r.TLS가 nil이 됩니다.
func TestServerPreservesTLSState(t *testing.T) {
	h := newHarness(t)

	o := h.observe(t, "h2")
	if !o.reqTLS {
		t.Error("HTTP/2에서 r.TLS가 nil — tlsTap이 ConnectionState를 가림")
	}
	if o.capture.Network.TLSVersion == 0 {
		t.Error("협상된 TLS 버전이 기록되지 않음")
	}
	if o.capture.Network.CipherName == "" {
		t.Error("협상된 암호가 기록되지 않음")
	}

	if o1 := h.observe(t, "http/1.1"); !o1.reqTLS {
		t.Error("HTTP/1.1에서 r.TLS가 nil")
	}
}

// TestServerCapturesHTTP1은 ALPN이 http/1.1로 떨어졌을 때의 경로를 검증합니다.
// 이쪽은 singleConnListener를 타므로 별도 회귀 대상입니다.
func TestServerCapturesHTTP1(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "http/1.1")

	if c.Network.ALPN != "http/1.1" {
		t.Errorf("협상된 ALPN = %q, want http/1.1", c.Network.ALPN)
	}
	if c.HTTP.Proto != "HTTP/1.1" {
		t.Errorf("HTTP proto = %q, want HTTP/1.1", c.HTTP.Proto)
	}
	if c.Network.JA4.ALPNChars != "h1" {
		t.Errorf("ALPNChars = %q, want h1", c.Network.JA4.ALPNChars)
	}
}

// TestServerJA4Stable은 같은 클라이언트가 여러 번 붙어도 JA4가 흔들리지 않는지
// 확인합니다. GREASE 처리나 정렬이 깨지면 여기서 잡힙니다.
func TestServerJA4Stable(t *testing.T) {
	h := newHarness(t)

	first := h.get(t, "h2")
	for i := range 3 {
		got := h.get(t, "h2")
		if got.Network.JA4.JA4 != first.Network.JA4.JA4 {
			t.Fatalf("%d번째 요청에서 JA4가 달라짐:\n  %s\n  %s",
				i+2, first.Network.JA4.JA4, got.Network.JA4.JA4)
		}
	}
}

// TestServerRecordsHeaders는 1층 정보가 캡처에 담기는지 확인합니다.
func TestServerRecordsHeaders(t *testing.T) {
	h := newHarness(t)
	c := h.get(t, "h2")

	if c.HTTP.UserAgent == "" {
		t.Error("User-Agent가 비어 있음")
	}
	if len(c.HTTP.HeaderNames) == 0 {
		t.Error("HeaderNames가 비어 있음")
	}
	// HeaderNames는 정렬되어 있어야 합니다(현재 계약).
	for i := 1; i < len(c.HTTP.HeaderNames); i++ {
		if c.HTTP.HeaderNames[i-1] > c.HTTP.HeaderNames[i] {
			t.Errorf("HeaderNames가 정렬되어 있지 않음: %v", c.HTTP.HeaderNames)
			break
		}
	}
	if c.HTTP.Method != "GET" {
		t.Errorf("Method = %q, want GET", c.HTTP.Method)
	}
	if c.HTTP.Path != "/" {
		t.Errorf("Path = %q, want /", c.HTTP.Path)
	}
}
