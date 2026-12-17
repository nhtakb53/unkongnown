package probe

import (
	"context"
	"crypto/tls"
	"io"
	"log/slog"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

// 계측기가 연결마다 다른 값을 내지 않는지 봅니다.
//
// 페이지 한 번 여는 데 브라우저는 연결을 여럿 엽니다. 서버가 세션 티켓을
// 주면 두 번째부터 그 티켓으로 재개를 제안하고, 제안하는 ClientHello에는
// 확장이 하나 더 붙어 JA4가 달라집니다. 서버가 실제로 받아 주는지와는
// 무관합니다 — 지문은 ClientHello에서 나오기 때문입니다.
//
//	연결 1  t13d1516h2_8daaf6152771_806a8c22fdea   전체 핸드셰이크
//	연결 2  t13d1517h2_8daaf6152771_a87ad97598a9   재개 제안
//
// 캡처는 측정된 요청을 실어 온 연결 하나만 기록하므로, 어느 쪽이 잡히는지가
// 운에 달립니다. macOS에서는 계속 첫 번째가 잡혀 통과했고 리눅스 러너에서는
// 세 번째가 잡혀 골든과 어긋났습니다. 엔진이 아니라 계측기가 흔들린 것입니다.
//
// Chrome이 필요 없습니다. Go 클라이언트도 재개할 때 pre_shared_key를 붙이므로
// 같은 성질을 그대로 드러냅니다.

func TestProbeServerIssuesNoSessionTickets(t *testing.T) {
	// 티켓이 오는지를 클라이언트 쪽에서 셉니다.
	//
	// ConnectionState().DidResume으로는 못 잡습니다. 서버가 연결마다
	// tls.Config를 새로 만들고 Go는 Config마다 티켓 키를 새로 뽑으므로,
	// 1번이 준 티켓을 2번이 풀지 못해 재개가 애초에 성립하지 않습니다.
	// 그런데도 ClientHello는 달라집니다 — 클라이언트가 재개를 제안하는
	// 것만으로 확장이 하나 붙기 때문입니다. 막아야 할 것은 성립한 재개가
	// 아니라 티켓 발급 자체입니다.
	counter := &ticketCounter{inner: tls.NewLRUClientSessionCache(8)}

	addr, _ := startBareProbeServer(t, nil)
	cfg := resumingClient()
	cfg.ClientSessionCache = counter

	for range 3 {
		speak(t, addr, cfg)
	}

	if n := counter.n.Load(); n != 0 {
		t.Errorf("세션 티켓을 %d장 받았습니다 — 서버가 발급하고 있습니다", n)
	}
}

// ticketCounter는 서버가 보낸 세션 티켓 수를 셉니다.
type ticketCounter struct {
	inner tls.ClientSessionCache
	n     atomic.Int64
}

func (c *ticketCounter) Put(key string, cs *tls.ClientSessionState) {
	c.n.Add(1)
	c.inner.Put(key, cs)
}

func (c *ticketCounter) Get(key string) (*tls.ClientSessionState, bool) {
	return c.inner.Get(key)
}

func TestJA4IsTheSameOnEveryConnection(t *testing.T) {
	// 앞의 시험은 서버 쪽 상태를 봅니다. 이쪽은 계측기가 실제로 내놓는
	// 값을 봅니다 — 우리가 지키려는 것이 그쪽입니다.
	rec := &ja4Recorder{}
	addr, _ := startBareProbeServer(t, slog.New(rec))
	cfg := resumingClient()

	const conns = 3
	for range conns {
		speak(t, addr, cfg)
	}

	// 서버는 핸드셰이크가 끝난 뒤에 기록하므로 잠시 기다립니다.
	seen := rec.waitFor(t, conns, 5*time.Second)
	if u := unique(seen); len(u) != 1 {
		t.Errorf("연결마다 JA4가 다릅니다 — 계측기가 흔들립니다:\n  %q", u)
	}
}

// resumingClient는 재개할 수 있는 클라이언트 설정입니다.
//
// 세션 캐시를 공유해야 두 번째 연결이 첫 번째의 티켓을 씁니다.
// h1로 붙습니다 — 아래 speak가 평문 요청 한 줄로 응답을 받아내려면
// h2 프레이밍이 없는 쪽이 간단합니다.
func resumingClient() *tls.Config {
	return &tls.Config{
		InsecureSkipVerify: true,
		ServerName:         "localhost",
		NextProtos:         []string{"http/1.1"},
		ClientSessionCache: tls.NewLRUClientSessionCache(8),
	}
}

// speak은 한 번 붙어 요청을 주고받고 닫습니다.
//
// # 왜 말을 걸어야 하는가
//
// 핸드셰이크 직후에 닫으면 아무것도 재개하지 못합니다. TLS 1.3에서
// NewSessionTicket은 핸드셰이크가 끝난 *뒤에* 따로 오고, 클라이언트는
// 레코드를 읽어야 그것을 받아 캐시에 넣기 때문입니다.
//
// 처음에 그것을 빠뜨렸더니 시험이 거짓으로 통과했습니다 — 티켓을 도로
// 켜도 초록이었습니다. 고장 주입이 아니었으면 몰랐을 것입니다.
func speak(t *testing.T, addr string, cfg *tls.Config) {
	t.Helper()

	c, err := tls.Dial("tcp", addr, cfg)
	if err != nil {
		t.Fatalf("접속: %v", err)
	}
	defer c.Close()

	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		t.Fatalf("마감시한: %v", err)
	}
	if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: localhost\r\nConnection: close\r\n\r\n"); err != nil {
		t.Fatalf("요청: %v", err)
	}
	// 끝까지 읽습니다. 티켓은 응답 사이사이에 섞여 옵니다.
	if _, err := io.Copy(io.Discard, c); err != nil {
		t.Fatalf("응답: %v", err)
	}

}

// startBareProbeServer는 서버만 띄우고 접속 주소를 돌려줍니다.
func startBareProbeServer(t *testing.T, log *slog.Logger) (addr string, srv *Server) {
	t.Helper()

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}
	srv = &Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          (&Collector{Label: "재개 시험"}).Handler(),
		HandshakeTimeout: 15 * time.Second,
		Log:              log,
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	return srv.BoundAddr().String(), srv
}

// ja4Recorder는 서버가 남기는 "연결" 로그에서 JA4만 모읍니다.
type ja4Recorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *ja4Recorder) Enabled(context.Context, slog.Level) bool { return true }
func (r *ja4Recorder) WithAttrs([]slog.Attr) slog.Handler       { return r }
func (r *ja4Recorder) WithGroup(string) slog.Handler            { return r }

func (r *ja4Recorder) Handle(_ context.Context, rec slog.Record) error {
	if rec.Message != "연결" {
		return nil
	}
	rec.Attrs(func(a slog.Attr) bool {
		if a.Key != "ja4" {
			return true
		}
		r.mu.Lock()
		r.seen = append(r.seen, a.Value.String())
		r.mu.Unlock()
		return false
	})
	return nil
}

func (r *ja4Recorder) all() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// waitFor는 관측된 연결이 want개가 될 때까지 기다립니다.
func (r *ja4Recorder) waitFor(t *testing.T, want int, timeout time.Duration) []string {
	t.Helper()

	deadline := time.Now().Add(timeout)
	for {
		got := r.all()
		if len(got) >= want {
			return got
		}
		if time.Now().After(deadline) {
			t.Fatalf("연결 %d개를 열었는데 %v 안에 %d개만 관측됨: %q",
				want, timeout, len(got), got)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func unique(in []string) []string {
	u := slices.Clone(in)
	slices.Sort(u)
	return slices.Compact(u)
}
