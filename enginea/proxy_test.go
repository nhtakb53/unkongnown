package enginea

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"

	utls "github.com/refraction-networking/utls"
)

// connectProxy는 CONNECT만 처리하는 최소 프록시입니다.
//
// 관을 뚫어 주기만 하고 안쪽은 안 봅니다. 진짜 프록시가 하는 일과 같고,
// 그래야 우리 TLS 지문이 그대로 대상에 갑니다.
type connectProxy struct {
	ln       net.Listener
	user     string
	pass     string
	mu       sync.Mutex
	targets  []string
	requests []string
}

func newConnectProxy(t *testing.T, user, pass string) *connectProxy {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("프록시 listen: %v", err)
	}
	p := &connectProxy{ln: ln, user: user, pass: pass}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go p.serve(c)
		}
	}()
	return p
}

func (p *connectProxy) addr() string { return p.ln.Addr().String() }

func (p *connectProxy) seen() ([]string, []string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.targets...), append([]string(nil), p.requests...)
}

func (p *connectProxy) serve(c net.Conn) {
	defer c.Close()
	br := bufio.NewReader(c)

	req, err := http.ReadRequest(br)
	if err != nil {
		return
	}
	p.mu.Lock()
	p.targets = append(p.targets, req.Host)
	p.requests = append(p.requests, req.Header.Get("User-Agent"))
	p.mu.Unlock()

	if req.Method != http.MethodConnect {
		fmt.Fprint(c, "HTTP/1.1 405 Method Not Allowed\r\n\r\n")
		return
	}
	if p.user != "" {
		want := "Basic " + base64.StdEncoding.EncodeToString([]byte(p.user+":"+p.pass))
		if req.Header.Get("Proxy-Authorization") != want {
			fmt.Fprint(c, "HTTP/1.1 407 Proxy Authentication Required\r\n\r\n")
			return
		}
	}

	up, err := net.DialTimeout("tcp", req.Host, 10*time.Second)
	if err != nil {
		fmt.Fprint(c, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
		return
	}
	defer up.Close()
	fmt.Fprint(c, "HTTP/1.1 200 Connection established\r\n\r\n")

	// 양방향으로 그대로 흘립니다. 안쪽은 안 봅니다.
	go func() { _, _ = io.Copy(up, br) }()
	_, _ = io.Copy(c, up)
}

func TestParseProxy(t *testing.T) {
	ok := map[string]string{
		"http://127.0.0.1:8080": "127.0.0.1:8080",
		"127.0.0.1:8080":        "127.0.0.1:8080", // 스킴 생략
		"https://프록시:3128":      "프록시:3128",
		"http://u:p@host:3128":  "host:3128",
	}
	for in, wantHost := range ok {
		u, err := parseProxy(in)
		if err != nil {
			t.Errorf("parseProxy(%q): %v", in, err)
			continue
		}
		if u.Host != wantHost {
			t.Errorf("parseProxy(%q).Host = %q, want %q", in, u.Host, wantHost)
		}
	}

	if u, err := parseProxy(""); u != nil || err != nil {
		t.Errorf("빈 문자열 = %v, %v — 프록시 없음이어야 합니다", u, err)
	}

	// 못 하는 것은 못 한다고 해야 합니다. 조용히 무시하면 프록시를 안
	// 타고 직접 나가면서 성공한 것처럼 보입니다.
	for _, bad := range []string{"socks5://host:1080", "socks5h://h:1", "ftp://h", "http://"} {
		if _, err := parseProxy(bad); err == nil {
			t.Errorf("parseProxy(%q)가 통과함", bad)
		}
	}
}

// TestProxyCarriesRequest는 프록시를 통해 실제로 오가는지 봅니다.
func TestProxyCarriesRequest(t *testing.T) {
	var gotHost string
	srv := newTLSEcho(t, func(r *http.Request) { gotHost = r.Host })
	p := newConnectProxy(t, "", "")

	c := New(Options{
		InsecureSkipVerify: true,
		Proxy:              "http://" + p.addr(),
		Timeout:            20 * time.Second,
	})
	defer c.Close()

	resp, err := c.Get(t.Context(), srv)
	if err != nil {
		t.Fatalf("프록시 경유 요청: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		t.Errorf("상태 = %d", resp.StatusCode)
	}

	targets, uas := p.seen()
	if len(targets) == 0 {
		t.Fatal("프록시를 안 거쳤습니다")
	}
	if gotHost == "" {
		t.Error("대상 서버가 요청을 못 받음")
	}
	t.Logf("프록시가 본 대상: %v · CONNECT UA: %.40s", targets, uas[0])
	if !strings.Contains(uas[0], "Chrome") {
		t.Errorf("CONNECT의 UA가 Chrome이 아님: %q", uas[0])
	}
}

// TestProxyPreservesTLSFingerprint는 프록시를 타도 0층 지문이 우리
// 것인지 봅니다. 이것이 CONNECT를 쓰는 이유입니다 — 프록시가 TLS를
// 다시 맺으면 대상이 보는 ClientHello가 프록시 것이 됩니다.
func TestProxyPreservesTLSFingerprint(t *testing.T) {
	want, _ := goldenJA4(t)

	direct := ja4Through(t, "")
	p := newConnectProxy(t, "", "")
	viaProxy := ja4Through(t, "http://"+p.addr())

	t.Logf("직접  : %s", direct)
	t.Logf("프록시: %s", viaProxy)

	if viaProxy != direct {
		t.Errorf("프록시를 타니 지문이 달라짐\n  직접  : %s\n  프록시: %s", direct, viaProxy)
	}
	if viaProxy != want {
		t.Errorf("프록시 경유 JA4가 골든과 다름\n  골든  : %s\n  프록시: %s", want, viaProxy)
	}
}

// ja4Through는 (프록시를 거쳐) 붙어 JA4를 잽니다.
func ja4Through(t *testing.T, proxy string) string {
	t.Helper()

	h := newHelloCatcher(t)
	spec, err := chromeSpec(false, false)
	if err != nil {
		t.Fatalf("스펙: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var raw net.Conn
	if proxy == "" {
		raw, err = net.DialTimeout("tcp", h.addr(), 5*time.Second)
	} else {
		u, perr := parseProxy(proxy)
		if perr != nil {
			t.Fatalf("프록시 주소: %v", perr)
		}
		raw, err = dialProxy(ctx, u, h.addr())
	}
	if err != nil {
		t.Fatalf("연결: %v", err)
	}
	defer raw.Close()

	u := utlsClient(raw, spec)
	defer u.Close()
	_ = u.HandshakeContext(ctx) // 서버가 끊으므로 실패가 정상입니다

	return h.wait(t).JA4
}

// TestProxyAuth는 인증이 필요한 프록시를 다루는지 봅니다.
func TestProxyAuth(t *testing.T) {
	srv := newTLSEcho(t, nil)
	p := newConnectProxy(t, "사용자", "암호")

	// 자격 증명 없이 → 407이 오류로 올라와야 합니다.
	bad := New(Options{
		InsecureSkipVerify: true, Proxy: "http://" + p.addr(), Timeout: 15 * time.Second,
	})
	defer bad.Close()
	if _, err := bad.Get(t.Context(), srv); err == nil {
		t.Error("자격 증명 없이 통과함")
	} else if !strings.Contains(err.Error(), "407") {
		t.Errorf("407을 안 알려줌: %v", err)
	}

	// 자격 증명과 함께 → 성공해야 합니다.
	//
	// URL을 손으로 이어 붙이면 안 됩니다. 한글 같은 문자는 net/url이
	// "invalid userinfo"로 거부합니다 — 실제로 그랬습니다.
	pu := url.URL{Scheme: "http", User: url.UserPassword("사용자", "암호"), Host: p.addr()}
	good := New(Options{
		InsecureSkipVerify: true,
		Proxy:              pu.String(),
		Timeout:            15 * time.Second,
	})
	defer good.Close()
	resp, err := good.Get(t.Context(), srv)
	if err != nil {
		t.Fatalf("자격 증명과 함께: %v", err)
	}
	resp.Body.Close()
}

// TestProxyRefusalIsClear는 프록시가 거절할 때 무엇이 문제인지
// 알려주는지 봅니다.
func TestProxyRefusalIsClear(t *testing.T) {
	// 아무도 안 듣는 주소
	c := New(Options{
		InsecureSkipVerify: true, Proxy: "http://127.0.0.1:1", Timeout: 10 * time.Second,
	})
	defer c.Close()

	_, err := c.Get(t.Context(), "https://127.0.0.1:9/")
	if err == nil {
		t.Fatal("죽은 프록시인데 성공함")
	}
	if !strings.Contains(err.Error(), "프록시") {
		t.Errorf("프록시 문제라고 안 알려줌: %v", err)
	}
}

// TestBadProxyFailsAtRequest는 잘못된 프록시 설정을 조용히 무시하지
// 않는지 봅니다. 무시하면 직접 나가면서도 성공한 것처럼 보입니다.
func TestBadProxyFailsAtRequest(t *testing.T) {
	srv := newTLSEcho(t, nil)
	c := New(Options{
		InsecureSkipVerify: true, Proxy: "socks5://127.0.0.1:1080", Timeout: 10 * time.Second,
	})
	defer c.Close()

	_, err := c.Get(t.Context(), srv)
	if err == nil {
		t.Fatal("지원하지 않는 프록시인데 성공함 — 직접 나갔을 수 있습니다")
	}
	if !strings.Contains(err.Error(), "SOCKS5") {
		t.Errorf("무엇이 문제인지 안 밝힘: %v", err)
	}
}

// newTLSEcho는 h2를 광고하는 최소 TLS 서버입니다.
func newTLSEcho(t *testing.T, onReq func(*http.Request)) string {
	t.Helper()
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if onReq != nil {
			onReq(r)
		}
		_, _ = w.Write([]byte("ok"))
	})
	_, url := newProbeServer(t, h)
	return url
}

// utlsClient는 우리 스펙으로 uTLS 클라이언트를 감쌉니다.
func utlsClient(raw net.Conn, spec *utls.ClientHelloSpec) *utls.UConn {
	u := utls.UClient(raw, &utls.Config{
		ServerName:         "wk-probe.localhost",
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2", "http/1.1"},
	}, utls.HelloCustom)
	_ = u.ApplyPreset(spec)
	return u
}

// TestProxyThatPipelinesIsRejected는 CONNECT 응답 뒤에 바이트를 더 보내는
// 프록시를 거부하는지 봅니다.
//
// 그 바이트는 우리 bufio 버퍼에 들어가는데, 그대로 진행하면 TLS
// 핸드셰이크의 첫 바이트를 잃습니다. 조용히 넘어가면 핸드셰이크가
// 알 수 없는 이유로 실패합니다.
func TestProxyThatPipelinesIsRejected(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	go func() {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		defer c.Close()
		br := bufio.NewReader(c)
		if _, err := http.ReadRequest(br); err != nil {
			return
		}
		// 200과 쓰레기를 한 번에 씁니다.
		//
		// 나눠 쓰면 두 조각으로 도착할 수 있고, 그러면 우리 쪽이 응답을
		// 다 읽는 시점에 덧붙은 바이트가 아직 안 와 있습니다. 검사는
		// 멀쩡한데 시험만 실패합니다 — macOS에서는 합쳐져서 통과하고
		// 리눅스 러너에서는 갈라져서 실패했습니다.
		fmt.Fprint(c, "HTTP/1.1 200 Connection established\r\n\r\n덧붙은 바이트")
		time.Sleep(500 * time.Millisecond)
	}()

	u, err := parseProxy("http://" + ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	conn, err := dialProxy(ctx, u, "example.com:443")
	if conn != nil {
		conn.Close()
	}
	if err == nil {
		t.Fatal("응답 뒤에 바이트를 더 보내는 프록시인데 통과함")
	}
	if !strings.Contains(err.Error(), "바이트") {
		t.Errorf("무엇이 문제인지 안 밝힘: %v", err)
	}
}
