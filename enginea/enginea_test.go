package enginea

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	utls "github.com/refraction-networking/utls"

	"github.com/nhtakb53/unkongnown/internal/golden"
)

// --- 0층: TLS 지문 ---

// TestJA4MatchesGolden은 사람이 직접 연 Chrome과 JA4가 같은지 봅니다.
// Engine A의 존재 이유가 이것입니다.
func TestJA4MatchesGolden(t *testing.T) {
	want, wantRaw := goldenJA4(t)
	got := captureHello(t, false, false)

	if got.JA4 != want {
		t.Errorf("JA4 불일치\n  골든: %s\n  실측: %s\n  골든 raw: %s\n  실측 raw: %s",
			want, got.JA4, wantRaw, got.JA4R)
	}
}

// TestPQSignaturesAreWhatCloseTheGap은 ML-DSA 보정이 실제로 그 차이를
// 메우는 것인지 확인합니다.
//
// 보정을 껐을 때도 일치한다면 보정은 아무 일도 안 하는 것이고, 그 코드는
// 있을 이유가 없습니다.
func TestPQSignaturesAreWhatCloseTheGap(t *testing.T) {
	want, _ := goldenJA4(t)

	withPQ := captureHello(t, false, false)
	withoutPQ := captureHello(t, true, false)

	if withPQ.JA4 != want {
		t.Fatalf("보정을 켰는데 불일치: %s", withPQ.JA4)
	}
	if withoutPQ.JA4 == want {
		t.Error("보정을 껐는데도 일치합니다. 보정이 하는 일이 없습니다")
	}
	// 앞 두 구획은 보정과 무관하게 이미 같아야 합니다.
	if pre(withoutPQ.JA4) != pre(want) {
		t.Errorf("보정 전 앞 구획이 다름: %s vs %s", pre(withoutPQ.JA4), pre(want))
	}
}

// pre는 JA4의 앞 두 구획(프로토콜·암호군확장 해시)입니다.
func pre(ja4 string) string {
	parts := strings.Split(ja4, "_")
	if len(parts) < 2 {
		return ja4
	}
	return parts[0] + "_" + parts[1]
}

// TestTrustAnchorIDsAreWhatCloseTheGap은 Trust Anchor Identifiers 확장이
// 실제로 151→152의 차이를 메우는 것인지 확인합니다.
//
// 이 확장을 빼면 확장 개수가 하나 줄어 JA4의 첫 구획(t13d1517h2 →
// t13d1516h2)부터 어긋나야 합니다. 빼도 같다면 이 확장은 하는 일이 없습니다.
func TestTrustAnchorIDsAreWhatCloseTheGap(t *testing.T) {
	want, _ := goldenJA4(t)

	with := captureHello(t, false, false)
	without := captureHello(t, false, true)

	if with.JA4 != want {
		t.Fatalf("확장을 실었는데 불일치: %s", with.JA4)
	}
	if without.JA4 == want {
		t.Error("확장을 뺐는데도 일치합니다. 확장이 하는 일이 없습니다")
	}
	if !strings.HasPrefix(without.JA4, "t13d1516h2_") {
		t.Errorf("확장을 뺀 첫 구획이 151 모양이 아님: %s", without.JA4)
	}
	if !strings.Contains(with.JA4R, ",ca34,") {
		t.Errorf("JA4_r에 ca34가 없음: %s", with.JA4R)
	}
	// 본문은 Chrome 154.0.8037.98에서 잰 186바이트, 앞 2바이트는 목록 길이 184입니다.
	// 159.0.8154.59도 같은 본문입니다.
	// (152.0.7977.76은 206바이트였습니다. major가 오르면 여기도 같이 옮깁니다.)
	if len(trustAnchorIDs) != 186 || trustAnchorIDs[0] != 0x00 || trustAnchorIDs[1] != 0xb8 {
		t.Errorf("trustAnchorIDs 본문이 잰 것과 다름: %d바이트", len(trustAnchorIDs))
	}
}

// captureHello는 우리 스펙으로 한 번 붙어 JA4를 잽니다.
func captureHello(t *testing.T, noPQ, noTAI bool) ja4Result {
	t.Helper()

	h := newHelloCatcher(t)
	spec, err := chromeSpec(noPQ, noTAI)
	if err != nil {
		t.Fatalf("스펙: %v", err)
	}

	c, err := netDial(h.addr())
	if err != nil {
		t.Fatalf("연결: %v", err)
	}
	defer c.Close()

	u := utls.UClient(c, &utls.Config{
		ServerName:         "wk-probe.localhost",
		InsecureSkipVerify: true,
		NextProtos:         []string{"h2", "http/1.1"},
	}, utls.HelloCustom)
	defer u.Close()

	if err := u.ApplyPreset(spec); err != nil {
		t.Fatalf("스펙 적용: %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = u.HandshakeContext(ctx) // 서버가 끊으므로 실패가 정상입니다.

	f := h.wait(t)
	return ja4Result{JA4: f.JA4, JA4R: f.JA4R}
}

type ja4Result struct{ JA4, JA4R string }

// --- 1층: HTTP/2 프레임과 헤더 순서 ---

// TestLayer1MatchesGolden은 Akamai 지문과 헤더 순서가 골든과 같은지 봅니다.
//
// x/net/http2의 Transport로는 넷 다 어긋났습니다(실측). 직접 쓴 이유가
// 이것이므로, 이 테스트가 그 결정을 지킵니다.
func TestLayer1MatchesGolden(t *testing.T) {
	want := loadGoldenH2(t)
	cap := captureOnce(t)

	if cap.HTTP2 == nil {
		t.Fatal("h2 지문이 안 잡힘")
	}
	if cap.HTTP2.Akamai != want.Akamai {
		t.Errorf("Akamai 불일치\n  골든: %s\n  실측: %s", want.Akamai, cap.HTTP2.Akamai)
	}
	if !eqStrings(want.HeaderOrder, cap.HTTP2.HeaderOrder) {
		t.Errorf("헤더 순서 불일치\n  골든: %v\n  실측: %v",
			want.HeaderOrder, cap.HTTP2.HeaderOrder)
	}
	if !eqStrings(want.PseudoHeaderOrder, cap.HTTP2.PseudoHeaderOrder) {
		t.Errorf("유사헤더 순서 불일치\n  골든: %v\n  실측: %v",
			want.PseudoHeaderOrder, cap.HTTP2.PseudoHeaderOrder)
	}
}

// --- 기능 ---

func TestGetReadsBody(t *testing.T) {
	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("안녕하세요"))
	}))

	resp, body := doGet(t, c, url)
	if resp.StatusCode != 200 {
		t.Errorf("상태 = %d", resp.StatusCode)
	}
	if string(body) != "안녕하세요" {
		t.Errorf("본문 = %q", body)
	}
	if resp.ProtoMajor != 2 {
		t.Errorf("프로토콜 = %s, want HTTP/2", resp.Proto)
	}
}

// TestLargeBodySpansManyFrames는 흐름 제어가 도는지 봅니다.
//
// 창을 소비 시점에 돌려주지 않으면 큰 응답에서 중간에 멈춥니다.
// 초기 창(6MB)보다 큰 본문을 받아야 이것이 드러납니다.
func TestLargeBodySpansManyFrames(t *testing.T) {
	const size = 9 << 20 // 6MB 초기 창보다 큼
	want := make([]byte, size)
	if _, err := rand.Read(want); err != nil {
		t.Fatal(err)
	}

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write(want)
	}))

	resp, got := doGet(t, c, url)
	defer resp.Body.Close()

	if len(got) != size {
		t.Fatalf("받은 크기 = %d, want %d: 흐름 제어에서 멈춘 것으로 보입니다",
			len(got), size)
	}
	if !bytes.Equal(got, want) {
		t.Error("내용이 다름")
	}
}

func TestPostSendsBody(t *testing.T) {
	var got []byte
	var mu sync.Mutex

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got = b
		mu.Unlock()
		_, _ = w.Write([]byte("받음"))
	}))

	want := strings.Repeat("가나다라마", 5000) // 한 프레임을 넘김
	req, err := http.NewRequest("POST", url, strings.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("content-type", "text/plain")

	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if string(got) != want {
		t.Errorf("서버가 받은 본문 길이 = %d, want %d", len(got), len(want))
	}
}

// TestDecompressesAllAdvertisedEncodings는 광고한 인코딩을 실제로 풀 수
// 있는지 봅니다. 광고만 하고 못 풀면 호출자가 압축된 바이트를 받습니다.
func TestDecompressesAllAdvertisedEncodings(t *testing.T) {
	const plain = "압축을 풀어야 읽을 수 있는 내용입니다."

	encoders := map[string]func([]byte) []byte{
		"gzip": func(b []byte) []byte {
			var buf bytes.Buffer
			zw := gzip.NewWriter(&buf)
			_, _ = zw.Write(b)
			_ = zw.Close()
			return buf.Bytes()
		},
		"br": func(b []byte) []byte {
			var buf bytes.Buffer
			bw := brotli.NewWriter(&buf)
			_, _ = bw.Write(b)
			_ = bw.Close()
			return buf.Bytes()
		},
		"zstd": func(b []byte) []byte {
			var buf bytes.Buffer
			zw, _ := zstd.NewWriter(&buf)
			_, _ = zw.Write(b)
			_ = zw.Close()
			return buf.Bytes()
		},
	}

	for name, enc := range encoders {
		t.Run(name, func(t *testing.T) {
			payload := enc([]byte(plain))
			c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Encoding", name)
				_, _ = w.Write(payload)
			}))

			resp, body := doGet(t, c, url)
			defer resp.Body.Close()
			if string(body) != plain {
				t.Errorf("%s를 못 품: %q", name, truncBytes(body))
			}
		})
	}
}

// TestUnknownEncodingPassesThrough는 모르는 인코딩에서 터지지 않는지 봅니다.
func TestUnknownEncodingPassesThrough(t *testing.T) {
	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "이상한것")
		_, _ = w.Write([]byte("날것"))
	}))

	resp, body := doGet(t, c, url)
	defer resp.Body.Close()
	if string(body) != "날것" {
		t.Errorf("본문 = %q", body)
	}
}

// TestConnectionIsReused는 연결을 돌려쓰는지 봅니다.
// 요청마다 새로 맺으면 세션 축에서 바로 티가 납니다.
func TestConnectionIsReused(t *testing.T) {
	var mu sync.Mutex
	conns := map[string]bool{}

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns[r.RemoteAddr] = true
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))

	for range 5 {
		resp, _ := doGet(t, c, url)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(conns) != 1 {
		t.Errorf("연결 %d개: 돌려쓰지 않고 있습니다", len(conns))
	}
}

// TestConcurrentRequestsShareOneConnection은 동시 요청이 한 연결 위에서
// 서로를 막지 않는지 봅니다.
//
// 읽기 루프가 한 스트림의 본문에 막히면 다른 스트림이 함께 멈춥니다.
// 그래서 본문을 채널이 아니라 버퍼로 받습니다.
func TestConcurrentRequestsShareOneConnection(t *testing.T) {
	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// 일부 응답은 크게 만들어 버퍼링을 강제합니다.
		if strings.Contains(r.URL.Path, "big") {
			_, _ = w.Write(bytes.Repeat([]byte("x"), 2<<20))
			return
		}
		_, _ = w.Write([]byte("작음"))
	}))

	var wg sync.WaitGroup
	errs := make(chan error, 20)
	for i := range 10 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			path := "small"
			if i%2 == 0 {
				path = "big"
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()

			resp, err := c.Get(ctx, url+path)
			if err != nil {
				errs <- err
				return
			}
			defer resp.Body.Close()
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Errorf("동시 요청 실패: %v", err)
	}
}

// TestH1PathDoesNotDegradeSilently는 h1으로 갈 때 지문이 조용히
// 나빠지지 않는지 봅니다.
//
// 예전에는 h2로 협상되지 않으면 오류를 냈습니다. 조용히 떨어지면 1층
// 지문이 달라진 채 성공한 척하게 되기 때문이었습니다. 지금은 h1에도
// 제 지문이 있으므로 거부하지 않습니다. 대신 실제로 h1 지문이
// 붙는지를 확인해야 합니다.
//
// 순서와 대소문자가 Chrome과 같은지는 TestEngineAMatchesChromeHTTP1이
// 봅니다. 여기서는 h1 경로를 탔는데도 h2 전용 헤더가 섞여 나가지
// 않는지만 봅니다.
func TestH1PathDoesNotDegradeSilently(t *testing.T) {
	srv, url := newHTTP1Server(t)
	defer srv.Close()

	var mu sync.Mutex
	var proto, priority, connection string

	srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		proto, priority, connection = r.Proto, r.Header.Get("Priority"), r.Header.Get("Connection")
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	})

	c := New(Options{InsecureSkipVerify: true, Timeout: 10 * time.Second})
	defer c.Close()

	resp, err := c.Get(t.Context(), url)
	if err != nil {
		t.Fatalf("h1 서버 요청: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if proto != "HTTP/1.1" {
		t.Errorf("프로토콜 = %q, want HTTP/1.1", proto)
	}
	if priority != "" {
		t.Errorf("h1인데 Priority가 감: %q. h2 전용 헤더입니다", priority)
	}
	if connection == "" {
		t.Error("h1인데 Connection이 없음")
	}
}

// TestChromeHeadersDoNotOverrideCaller는 호출자가 정한 헤더를 덮지
// 않는지 봅니다.
func TestChromeHeadersDoNotOverrideCaller(t *testing.T) {
	req, _ := http.NewRequest("GET", "https://x/", nil)
	req.Header.Set("user-agent", "내가 정한 UA")
	req.Header.Set("accept-language", "en-US")

	(&Client{}).applyHeaders(req, "h2")

	if got := req.Header.Get("user-agent"); got != "내가 정한 UA" {
		t.Errorf("user-agent가 덮임: %q", got)
	}
	if got := req.Header.Get("accept-language"); got != "en-US" {
		t.Errorf("accept-language가 덮임: %q", got)
	}
	// 안 정한 것은 채워야 합니다.
	if req.Header.Get("sec-fetch-dest") == "" {
		t.Error("sec-fetch-dest가 안 채워짐")
	}
}

// TestHopByHopHeadersAreDropped는 HTTP/2에서 금지된 헤더를 거르는지 봅니다.
// 보내면 서버가 연결을 끊습니다.
func TestHopByHopHeadersAreDropped(t *testing.T) {
	for _, name := range []string{"connection", "keep-alive", "transfer-encoding", "upgrade", "host"} {
		if !isHopByHop(name) {
			t.Errorf("%s가 안 걸러짐", name)
		}
	}
	for _, name := range []string{"accept", "cookie", "user-agent"} {
		if isHopByHop(name) {
			t.Errorf("%s가 잘못 걸러짐", name)
		}
	}
}

func TestAddrOfDefaultsTo443(t *testing.T) {
	tests := map[string]string{
		"https://example.com/":      "example.com:443",
		"https://example.com:8443/": "example.com:8443",
		"https://127.0.0.1:9/x":     "127.0.0.1:9",
	}
	for in, want := range tests {
		req, err := http.NewRequest("GET", in, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := addrOf(req.URL); got != want {
			t.Errorf("addrOf(%s) = %q, want %q", in, got, want)
		}
	}
}

func truncBytes(b []byte) string {
	if len(b) > 60 {
		return string(b[:60]) + "…"
	}
	return string(b)
}

// TestEngineAMatchesGoldenExceptJS는 Engine A 캡처 전체를 골든과
// 대조합니다.
//
// JS만 다를 수 있습니다. Engine A는 브라우저 없는 경로라 2~4층이
// 애초에 없습니다. 그 외에 하나라도 어긋나면 0·1층이 깨진 것입니다.
//
// 실제로 이 대조에서 두 개를 잡았습니다. Accept-Language와 Sec-Ch-Ua를
// 그럴듯하게 적었는데 골든의 실제 값과 달랐습니다.
func TestEngineAMatchesGoldenExceptJS(t *testing.T) {
	path, err := chromeGoldenPath()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	want, err := golden.Load(path)
	if err != nil {
		t.Fatalf("골든을 읽지 못했습니다 (%s): %v", path, err)
	}

	got := captureOnce(t)
	got.Label = "Engine A"

	d := golden.Compare(want, got)
	for _, e := range d.Entries {
		if e.Equal {
			continue
		}
		// JS 부재는 설계입니다.
		if strings.HasPrefix(e.Field, "js.") {
			continue
		}
		t.Errorf("%s 불일치\n  골든: %s %v\n  실측: %s %v",
			e.Field, e.Want, e.OnlyWant, e.Got, e.OnlyGot)
	}
	t.Logf("총 %d개 검사, JS 외 불일치 없음", len(d.Entries))
}

// TestStreamIDsIncreaseUnderConcurrency는 동시 요청에서 스트림 번호가
// 순서대로 나가는지 봅니다.
//
// 번호를 먼저 받아 두고 나중에 쓰면 3번이 1번보다 먼저 나갈 수 있습니다.
// HTTP/2는 새 스트림 번호가 계속 커져야 한다고 규정하므로 서버가
// PROTOCOL_ERROR로 연결을 끊습니다. 실제로 겪은 고장입니다.
func TestStreamIDsIncreaseUnderConcurrency(t *testing.T) {
	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))

	// 한 연결 위에서 여러 번 몰아칩니다. 경합이라 한 번으로는 안 잡힙니다.
	for round := range 20 {
		var wg sync.WaitGroup
		errs := make(chan error, 16)
		for range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				resp, err := c.Get(t.Context(), url)
				if err != nil {
					errs <- err
					return
				}
				_, _ = io.Copy(io.Discard, resp.Body)
				resp.Body.Close()
			}()
		}
		wg.Wait()
		close(errs)

		for err := range errs {
			t.Fatalf("%d회차에서 실패: %v", round+1, err)
		}
	}
}
