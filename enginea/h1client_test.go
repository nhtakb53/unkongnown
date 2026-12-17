package enginea

import (
	"bytes"
	"compress/gzip"
	"crypto/tls"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// newH1Server는 http/1.1만 광고하는 TLS 서버입니다.
func newH1Server(t *testing.T, h http.Handler) (*Client, string) {
	t.Helper()

	srv := httptest.NewUnstartedServer(h)
	srv.TLS = &tls.Config{NextProtos: []string{"http/1.1"}}
	srv.StartTLS()
	t.Cleanup(srv.Close)

	c := New(Options{InsecureSkipVerify: true, Timeout: 30 * time.Second})
	t.Cleanup(c.Close)
	return c, srv.URL + "/"
}

// TestH1ServerIsReachable은 h1 사이트에 붙는지 봅니다.
//
// 예전에는 h2로 협상되지 않으면 오류를 냈습니다. 실측한 17곳 중
// 5곳(29%)이 h1이라 요청 한 번도 못 보내던 상태였습니다.
func TestH1ServerIsReachable(t *testing.T) {
	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("h1 응답"))
	}))

	resp, err := c.Get(t.Context(), url)
	if err != nil {
		t.Fatalf("h1 요청: %v", err)
	}
	defer resp.Body.Close()

	if resp.ProtoMajor != 1 {
		t.Errorf("프로토콜 = %s, want HTTP/1.1", resp.Proto)
	}
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "h1 응답" {
		t.Errorf("본문 = %q", b)
	}
}

// TestH1ReusesConnection은 h1에서도 연결을 돌려쓰는지 봅니다.
// 요청마다 새로 맺으면 세션 축에서 바로 티가 납니다.
func TestH1ReusesConnection(t *testing.T) {
	var mu sync.Mutex
	conns := map[string]bool{}

	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns[r.RemoteAddr] = true
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))

	for range 4 {
		resp, err := c.Get(t.Context(), url)
		if err != nil {
			t.Fatalf("요청: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(conns) != 1 {
		t.Errorf("연결 %d개 — h1에서 돌려쓰지 않고 있습니다", len(conns))
	}
}

// TestH1DrainsBodyBeforeReuse는 본문을 끝까지 안 읽고 닫아도 연결을
// 이어 쓰는지 봅니다.
//
// 남은 본문을 비우지 않으면 다음 응답이 앞 본문의 나머지부터 읽어
// 깨집니다. 그때 재시도가 새 연결로 살려 주긴 하지만, 그러면 요청마다
// 연결이 하나씩 늘어납니다 — 세션 축에서 바로 티가 나는 모양입니다.
//
// 그래서 "다음 요청이 성공하는가"로는 부족하고 연결 수를 세야 합니다.
func TestH1DrainsBodyBeforeReuse(t *testing.T) {
	var mu sync.Mutex
	conns := map[string]bool{}

	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns[r.RemoteAddr] = true
		mu.Unlock()
		if strings.HasSuffix(r.URL.Path, "big") {
			_, _ = w.Write(bytes.Repeat([]byte("가"), 30000))
			return
		}
		_, _ = w.Write([]byte("작음"))
	}))

	// 큰 응답을 한 바이트만 읽고 닫기를 반복합니다.
	for range 3 {
		resp, err := c.Get(t.Context(), url+"big")
		if err != nil {
			t.Fatalf("요청: %v", err)
		}
		one := make([]byte, 1)
		_, _ = resp.Body.Read(one)
		resp.Body.Close()
	}

	// 다음 응답이 멀쩡해야 합니다.
	resp, err := c.Get(t.Context(), url+"small")
	if err != nil {
		t.Fatalf("마지막 요청: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if string(b) != "작음" {
		t.Errorf("본문 = %q — 앞 응답의 나머지가 섞였습니다", truncBytes(b))
	}

	mu.Lock()
	defer mu.Unlock()
	if len(conns) != 1 {
		t.Errorf("연결 %d개 — 본문을 안 비워서 연결을 버리고 있습니다", len(conns))
	}
}

// TestH1SendsBody는 POST 본문이 h1으로 제대로 가는지 봅니다.
func TestH1SendsBody(t *testing.T) {
	var mu sync.Mutex
	var got, gotLen string

	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		got, gotLen = string(b), r.Header.Get("Content-Length")
		mu.Unlock()
		_, _ = w.Write([]byte("받음"))
	}))

	want := strings.Repeat("가나다", 500)
	req, err := http.NewRequestWithContext(t.Context(), "POST", url, strings.NewReader(want))
	if err != nil {
		t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if got != want {
		t.Errorf("본문 길이 = %d, want %d", len(got), len(want))
	}
	if gotLen == "" {
		t.Error("Content-Length가 안 갔습니다")
	}
}

// TestH1Decompresses는 h1에서도 압축을 푸는지 봅니다.
func TestH1Decompresses(t *testing.T) {
	const plain = "압축된 h1 응답입니다."
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write([]byte(plain))
	_ = zw.Close()
	payload := buf.Bytes()

	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Encoding", "gzip")
		_, _ = w.Write(payload)
	}))

	resp, err := c.Get(t.Context(), url)
	if err != nil {
		t.Fatalf("요청: %v", err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if string(b) != plain {
		t.Errorf("본문 = %q — h1에서 압축이 안 풀립니다", truncBytes(b))
	}
}

// TestProtocolDispatch는 사이트가 광고하는 대로 갈라지는지 봅니다.
func TestProtocolDispatch(t *testing.T) {
	// h1만 광고하는 쪽
	c1, url1 := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Proto))
	}))
	resp1, err := c1.Get(t.Context(), url1)
	if err != nil {
		t.Fatalf("h1: %v", err)
	}
	b1, _ := io.ReadAll(resp1.Body)
	resp1.Body.Close()
	if string(b1) != "HTTP/1.1" {
		t.Errorf("h1 서버인데 %q로 붙음", b1)
	}

	// h2를 광고하는 쪽 (프로브 서버)
	c2, url2 := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(r.Proto))
	}))
	resp2, err := c2.Get(t.Context(), url2)
	if err != nil {
		t.Fatalf("h2: %v", err)
	}
	b2, _ := io.ReadAll(resp2.Body)
	resp2.Body.Close()
	if string(b2) != "HTTP/2.0" {
		t.Errorf("h2 서버인데 %q로 붙음", b2)
	}
}

// TestH1CookiesAndReferer는 h1에서도 브라우징 맥락이 붙는지 봅니다.
func TestH1CookiesAndReferer(t *testing.T) {
	type seen struct{ cookie, referer, connection, priority string }
	var mu sync.Mutex
	var rows []seen

	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		rows = append(rows, seen{
			r.Header.Get("Cookie"), r.Header.Get("Referer"),
			r.Header.Get("Connection"), r.Header.Get("Priority"),
		})
		mu.Unlock()
		if r.URL.Path == "/" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "h1", Path: "/"})
		}
		_, _ = w.Write([]byte("ok"))
	}))

	for _, p := range []string{"", "second"} {
		resp, err := c.Get(t.Context(), url+p)
		if err != nil {
			t.Fatalf("요청: %v", err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(rows) != 2 {
		t.Fatalf("요청 %d건", len(rows))
	}
	if rows[1].cookie != "sid=h1" {
		t.Errorf("두 번째 쿠키 = %q", rows[1].cookie)
	}
	if rows[1].referer == "" {
		t.Error("두 번째 리퍼러가 없음")
	}
	// h1에만 있는 것과 h2에만 있는 것.
	if rows[0].connection == "" {
		t.Error("h1인데 Connection이 없음")
	}
	if rows[0].priority != "" {
		t.Errorf("h1인데 Priority가 감: %q — h2 전용 헤더입니다", rows[0].priority)
	}
}

// TestH1DropsConnectionOnLargeAbandonedBody는 큰 응답을 중간에 버릴 때
// 비우지 않고 끊는지 봅니다.
//
// net/http의 본문은 Close에서 남은 것을 무한정 비웁니다. 로컬에서는
// 빨라 안 보이지만 느린 원격에서 큰 파일을 포기하면 그만큼 매달립니다.
// 연결 하나 살리자고 치를 값이 아닙니다.
func TestH1DropsConnectionOnLargeAbandonedBody(t *testing.T) {
	var mu sync.Mutex
	conns := map[string]bool{}

	big := bytes.Repeat([]byte("x"), 4*drainLimit)
	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns[r.RemoteAddr] = true
		mu.Unlock()
		_, _ = w.Write(big)
	}))

	for range 3 {
		resp, err := c.Get(t.Context(), url)
		if err != nil {
			t.Fatalf("요청: %v", err)
		}
		one := make([]byte, 1)
		_, _ = resp.Body.Read(one)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(conns) < 3 {
		t.Errorf("연결 %d개 — 큰 본문을 비우며 연결을 붙들고 있습니다", len(conns))
	}
}

// TestH1KeepsConnectionOnFullRead는 다 읽으면 연결을 살리는지 봅니다.
// 큰 응답이어도 끝까지 읽었으면 버릴 것이 없습니다.
func TestH1KeepsConnectionOnFullRead(t *testing.T) {
	var mu sync.Mutex
	conns := map[string]bool{}

	big := bytes.Repeat([]byte("x"), 4*drainLimit)
	c, url := newH1Server(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		conns[r.RemoteAddr] = true
		mu.Unlock()
		_, _ = w.Write(big)
	}))

	for range 3 {
		resp, err := c.Get(t.Context(), url)
		if err != nil {
			t.Fatalf("요청: %v", err)
		}
		n, _ := io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
		if n != int64(len(big)) {
			t.Fatalf("받은 크기 %d, want %d", n, len(big))
		}
	}

	mu.Lock()
	defer mu.Unlock()
	if len(conns) != 1 {
		t.Errorf("연결 %d개 — 다 읽었는데 연결을 버렸습니다", len(conns))
	}
}
