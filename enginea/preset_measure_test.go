package enginea

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	utls "github.com/refraction-networking/utls"

	"github.com/nhtakb53/unkongnown/internal/clienthello"
	"github.com/nhtakb53/unkongnown/internal/golden"
	"github.com/nhtakb53/unkongnown/internal/ja4"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
	"github.com/nhtakb53/unkongnown/internal/tap"
)

// 이 파일은 구현이 아니라 실측입니다.
//
// uTLS는 Chrome ClientHello 프리셋을 여럿 제공하지만 최신은 133이고
// 우리 골든은 151입니다. 18버전 차이가 실제로 지문에 나타나는지, 어느
// 프리셋이 가장 가까운지 재봅니다. 짐작으로 고르면 안 됩니다.

// goldenJA4는 사람이 직접 연 Chrome 151에서 뜬 기준선입니다.
func goldenJA4(t *testing.T) (hash, raw string) {
	t.Helper()

	p, err := chromeGoldenPath()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("골든을 읽지 못했습니다 (%s): %v", p, err)
	}
	var d struct {
		Network struct {
			JA4 struct {
				JA4  string `json:"ja4"`
				JA4R string `json:"ja4_r"`
			} `json:"ja4"`
		} `json:"network"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("골든 읽기: %v", err)
	}
	return d.Network.JA4.JA4, d.Network.JA4.JA4R
}

// helloCatcher는 ClientHello만 받아 JA4를 계산하고 끊는 서버입니다.
//
// 완전한 TLS 종단이 필요 없습니다. 재려는 것은 클라이언트가 무엇을
// 보내는가뿐이고, 핸드셰이크를 끝까지 갈 필요는 없습니다.
type helloCatcher struct {
	ln   net.Listener
	seen chan ja4.Fingerprint
}

func newHelloCatcher(t *testing.T) *helloCatcher {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	h := &helloCatcher{ln: ln, seen: make(chan ja4.Fingerprint, 8)}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go h.handle(c)
		}
	}()
	return h
}

func (h *helloCatcher) handle(c net.Conn) {
	defer c.Close()
	_ = c.SetDeadline(time.Now().Add(5 * time.Second))

	tc := tap.NewConn(c, 16*1024)
	// ClientHello 하나를 읽어냅니다. 레코드 재조립은 파서가 합니다.
	buf := make([]byte, 8*1024)
	for range 8 {
		n, err := tc.Read(buf)
		if err != nil || n == 0 {
			break
		}
		if info, err := clienthello.Parse(tc.Recorded()); err == nil {
			select {
			case h.seen <- ja4.Compute(info, ja4.TCP):
			default:
			}
			return
		}
	}
}

func (h *helloCatcher) addr() string { return h.ln.Addr().String() }

func (h *helloCatcher) wait(t *testing.T) ja4.Fingerprint {
	t.Helper()
	select {
	case f := <-h.seen:
		return f
	case <-time.After(5 * time.Second):
		t.Fatal("ClientHello가 오지 않음")
		return ja4.Fingerprint{}
	}
}

// dialPreset은 주어진 프리셋으로 핸드셰이크를 시도합니다.
// 서버가 도중에 끊으므로 오류는 무시합니다 — 우리는 보낸 것만 봅니다.
func dialPreset(addr string, id utls.ClientHelloID) error {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()

	u := utls.UClient(c, &utls.Config{
		ServerName:         "wk-probe.localhost",
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2", "http/1.1"},
	}, id)
	defer u.Close()

	_ = u.SetDeadline(time.Now().Add(3 * time.Second))
	_ = u.Handshake() // 서버가 끊으므로 실패가 정상입니다.
	return nil
}

// TestMeasurePresetsAgainstGolden은 어느 프리셋이 골든에 가장 가까운지
// 잽니다. 판정이 아니라 측정입니다 — 실패시키지 않고 표를 남깁니다.
func TestMeasurePresetsAgainstGolden(t *testing.T) {
	wantHash, wantRaw := goldenJA4(t)
	h := newHelloCatcher(t)

	presets := []struct {
		name string
		id   utls.ClientHelloID
	}{
		{"Chrome_133", utls.HelloChrome_133},
		{"Chrome_131", utls.HelloChrome_131},
		{"Chrome_120", utls.HelloChrome_120},
		{"Chrome_120_PQ", utls.HelloChrome_120_PQ},
		{"Chrome_115_PQ", utls.HelloChrome_115_PQ},
		{"Chrome_Auto", utls.HelloChrome_Auto},
	}

	t.Logf("골든 (Chrome 151): %s", wantHash)
	t.Logf("골든 JA4_r        : %s", wantRaw)
	t.Log(strings.Repeat("─", 78))

	var best string
	bestScore := -1

	for _, p := range presets {
		if err := dialPreset(h.addr(), p.id); err != nil {
			t.Logf("%-14s 연결 실패: %v", p.name, err)
			continue
		}
		got := h.wait(t)

		mark := " "
		if got.JA4 == wantHash {
			mark = "★"
		}
		score := rawScore(wantRaw, got.JA4R)
		if score > bestScore {
			best, bestScore = p.name, score
		}
		t.Logf("%s %-14s %s  (일치 %d/3)", mark, p.name, got.JA4, score)
	}

	t.Log(strings.Repeat("─", 78))
	t.Logf("가장 가까움: %s (%d/3 구획 일치)", best, bestScore)

	// 또한 Go 표준 클라이언트를 대조군으로 재둡니다.
	if err := dialStdlib(h.addr()); err == nil {
		got := h.wait(t)
		t.Logf("  %-14s %s  (대조군)", "Go 표준", got.JA4)
	}
}

// rawScore는 JA4_r의 세 구획(암호군·확장·서명알고리즘) 중 몇 개가
// 일치하는지 셉니다. 해시는 "다르다"만 알려주지만 구획은 어디가
// 다른지 알려줍니다.
func rawScore(want, got string) int {
	w, g := splitRaw(want), splitRaw(got)
	n := 0
	for i := range w {
		if i < len(g) && w[i] == g[i] {
			n++
		}
	}
	return n
}

func splitRaw(raw string) []string {
	parts := strings.Split(raw, "_")
	if len(parts) < 4 {
		return nil
	}
	return parts[1:4] // 암호군, 확장, 서명알고리즘
}

func dialStdlib(addr string) error {
	c, err := net.DialTimeout("tcp", addr, 3*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()

	tc := tls.Client(c, &tls.Config{
		ServerName:         "wk-probe.localhost",
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2", "http/1.1"},
	})
	defer tc.Close()
	_ = tc.SetDeadline(time.Now().Add(3 * time.Second))
	_ = tc.Handshake()
	return nil
}

// TestMeasurePresetRawSections는 가장 가까운 프리셋이 골든과 어디가
// 다른지 구획별로 보여줍니다. 무엇을 고쳐야 하는지가 곧 이 목록입니다.
func TestMeasurePresetRawSections(t *testing.T) {
	_, wantRaw := goldenJA4(t)
	h := newHelloCatcher(t)

	if err := dialPreset(h.addr(), utls.HelloChrome_133); err != nil {
		t.Skipf("연결 실패: %v", err)
	}
	got := h.wait(t)

	names := []string{"암호군", "확장", "서명알고리즘"}
	w, g := splitRaw(wantRaw), splitRaw(got.JA4R)

	for i, name := range names {
		if i >= len(w) || i >= len(g) {
			continue
		}
		if w[i] == g[i] {
			t.Logf("✅ %s 일치", name)
			continue
		}
		t.Logf("❌ %s 불일치", name)
		t.Logf("    골든 : %s", w[i])
		t.Logf("    133  : %s", g[i])
		onlyWant, onlyGot := setDiff(w[i], g[i])
		if len(onlyWant) > 0 {
			t.Logf("    골든에만: %s", strings.Join(onlyWant, ","))
		}
		if len(onlyGot) > 0 {
			t.Logf("    133에만 : %s", strings.Join(onlyGot, ","))
		}
	}
}

// setDiff는 쉼표 목록 두 개를 집합으로 비교합니다.
// 순서 차이와 구성 차이는 고치는 방법이 다르므로 나눠 봐야 합니다.
func setDiff(want, got string) (onlyWant, onlyGot []string) {
	ws := strings.Split(want, ",")
	gs := strings.Split(got, ",")
	wm, gm := map[string]bool{}, map[string]bool{}
	for _, x := range ws {
		wm[x] = true
	}
	for _, x := range gs {
		gm[x] = true
	}
	for _, x := range ws {
		if !gm[x] {
			onlyWant = append(onlyWant, x)
		}
	}
	for _, x := range gs {
		if !wm[x] {
			onlyGot = append(onlyGot, x)
		}
	}
	return
}

// newProbeServer는 실제 TLS 종단까지 하는 프로브를 띄웁니다.
// HTTP/2 지문까지 재려면 핸드셰이크가 끝까지 가야 합니다.
func newProbeServer(t *testing.T, h http.Handler) (*probe.Server, string) {
	t.Helper()

	cert, err := selfsign.Certificate("wk-probe.localhost", "localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}
	srv := &probe.Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          h,
		HandshakeTimeout: 10 * time.Second,
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	// 호스트명으로 붙습니다. IP로 붙으면 SNI 확장이 아예 빠져 JA4가
	// 달라집니다 — t13d1516h2가 t13i1515h2가 됩니다(d=domain, i=IP,
	// 확장 16개→15개). 실제 사용은 호스트명이므로 시험도 그래야 합니다.
	_, port, err := net.SplitHostPort(srv.BoundAddr().String())
	if err != nil {
		t.Fatalf("포트: %v", err)
	}
	return srv, fmt.Sprintf("https://%s:%s/", probeHostname, port)
}

// probeHostname은 계측용 호스트명입니다. .localhost는 127.0.0.1로
// 풀리므로 별도 설정 없이 씁니다.
const probeHostname = "wk-probe.localhost"

// --- 공용 도우미 ---

func netDial(addr string) (net.Conn, error) {
	return net.DialTimeout("tcp", addr, 3*time.Second)
}

// newEngineAServer는 프로브 서버(h2 종단)와 Engine A 클라이언트를 짝지어 줍니다.
func newEngineAServer(t *testing.T, h http.Handler) (*Client, string) {
	t.Helper()
	_, url := newProbeServer(t, h)
	c := New(Options{InsecureSkipVerify: true, Timeout: 60 * time.Second})
	t.Cleanup(c.Close)
	return c, url
}

func doGet(t *testing.T, c *Client, url string) (*http.Response, []byte) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	t.Cleanup(cancel)

	resp, err := c.Get(ctx, url)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatalf("본문 읽기: %v", err)
	}
	return resp, body
}

// newHTTP1Server는 h2를 광고하지 않는 TLS 서버입니다.
// h2 협상 실패 경로를 시험하는 데 씁니다.
func newHTTP1Server(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(http.HandlerFunc(
		func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte("http/1.1만 합니다"))
		}))
	// TLSConfig에 h2를 넣지 않으면 http/1.1로만 협상됩니다.
	srv.TLS = &tls.Config{NextProtos: []string{"http/1.1"}}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	return srv, srv.URL + "/"
}

// chromeGoldenPath는 이 플랫폼의 Chrome 골든 경로입니다.
//
// 0층·1층은 플랫폼을 안 타는 것으로 실측됐습니다 — Windows와 macOS의
// JA4와 h2 지문이 같았습니다. 그래도 이 플랫폼 것이 있으면 그것을
// 씁니다. 확인된 사실이지 보장은 아니기 때문입니다.
func chromeGoldenPath() (string, error) {
	p, _, err := golden.ChromePath()
	return p, err
}
