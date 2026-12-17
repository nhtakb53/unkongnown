// Package probe는 접속한 브라우저의 지문을 계층별로 수집하는 계측 서버입니다.
//
// 표준 http.Server에 TLS를 맡기지 않고 연결을 직접 받는 이유는, 측정 대상이
// 바로 그 TLS 핸드셰이크이기 때문입니다. 소켓을 직접 쥐고 있어야 암호화 이전의
// raw 바이트(ClientHello)를 볼 수 있습니다.
//
//	Accept ─▶ tap(도청) ─▶ tls.Server ─▶ ALPN 분기 ─▶ HTTP/2 또는 HTTP/1.1
package probe

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/internal/clienthello"
	"github.com/nhtakb53/unkongnown/internal/ja4"
	"github.com/nhtakb53/unkongnown/internal/tap"
)

// Network는 한 연결에서 수집한 네트워크 계층(0층) 지문입니다.
type Network struct {
	JA4        ja4.Fingerprint `json:"ja4"`
	ALPN       string          `json:"negotiated_alpn"`
	TLSVersion uint16          `json:"negotiated_tls_version"`
	CipherName string          `json:"negotiated_cipher"`
	RemoteAddr string          `json:"remote_addr"`

	// ConnID는 이 서버가 받은 연결의 일련번호입니다(1부터).
	//
	// 요청을 연결에 귀속시키려면 필요합니다. 연결 재사용은 세션 축의
	// 신호입니다 — 진짜 브라우저는 연결을 풀에 넣고 돌려쓰지만, 소박한
	// HTTP 클라이언트는 요청마다 새로 맺는 일이 흔합니다.
	ConnID int `json:"conn_id"`
}

// ctxKey는 요청 컨텍스트에 Network를 담기 위한 비공개 키 타입입니다.
type ctxKey struct{}

// NetworkFrom은 요청 컨텍스트에서 네트워크 지문을 꺼냅니다.
// 핸들러는 이 함수로 자신을 부른 연결의 TLS 지문에 접근합니다.
func NetworkFrom(ctx context.Context) (*Network, bool) {
	n, ok := ctx.Value(ctxKey{}).(*Network)
	return n, ok
}

// Server는 프로브 서버입니다.
type Server struct {
	Addr    string
	Cert    tls.Certificate
	Handler http.Handler
	Log     *slog.Logger

	// HandshakeTimeout은 ClientHello 수집과 TLS 핸드셰이크에 허용할 시간입니다.
	HandshakeTimeout time.Duration

	// ALPN은 광고할 프로토콜입니다. 비우면 h2를 먼저 광고합니다.
	//
	// []string{"http/1.1"}로 두면 h1으로만 붙게 강제할 수 있습니다.
	// 한국 레거시 사이트가 h1이라 그쪽 지문을 재려면 필요합니다.
	ALPN []string

	ln net.Listener
	wg sync.WaitGroup

	// 활성 연결 추적. Close가 리스너만 닫으면 이미 열린 연결은 살아남습니다.
	// HTTP/2 클라이언트는 연결을 풀에 넣고 유지하므로, 이걸 정리하지 않으면
	// 종료가 영원히 끝나지 않습니다.
	mu      sync.Mutex
	conns   map[net.Conn]struct{}
	closing bool
	nextID  int
}

// newConnID는 연결 일련번호를 발급합니다.
func (s *Server) newConnID() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.nextID++
	return s.nextID
}

// trackConn은 연결을 활성 목록에 넣습니다.
// 이미 종료 중이면 false를 돌려주고, 호출자는 연결을 바로 닫아야 합니다.
func (s *Server) trackConn(c net.Conn) bool {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.closing {
		return false
	}
	if s.conns == nil {
		s.conns = make(map[net.Conn]struct{})
	}
	s.conns[c] = struct{}{}
	return true
}

func (s *Server) untrackConn(c net.Conn) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.conns, c)
}

// Addr는 실제로 바인딩된 주소를 돌려줍니다(포트 0으로 띄웠을 때 유용).
func (s *Server) BoundAddr() net.Addr {
	if s.ln == nil {
		return nil
	}
	return s.ln.Addr()
}

// Listen은 소켓을 열기만 하고 서빙은 시작하지 않습니다.
// 테스트에서 실제 포트를 먼저 알아내야 할 때 씁니다.
func (s *Server) Listen() error {
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	s.ln = &tap.Listener{Listener: ln}
	return nil
}

// Serve는 연결을 받기 시작합니다. Listen이 아직 안 됐으면 먼저 호출합니다.
func (s *Server) Serve() error {
	if s.ln == nil {
		if err := s.Listen(); err != nil {
			return err
		}
	}
	if s.Log == nil {
		s.Log = slog.Default()
	}
	if s.HandshakeTimeout == 0 {
		s.HandshakeTimeout = 10 * time.Second
	}

	for {
		c, err := s.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				s.wg.Wait()
				return nil
			}
			return err
		}
		s.wg.Add(1)
		go func() {
			defer s.wg.Done()
			s.handleConn(c.(*tap.Conn))
		}()
	}
}

// Close는 리스너와 활성 연결을 모두 닫고, 처리 goroutine이 끝나기를 기다립니다.
//
// 활성 연결을 함께 닫아야 하는 이유는 HTTP/2 때문입니다. h2 클라이언트는
// 요청이 끝나도 연결을 풀에 두고 재사용하므로, 리스너만 닫으면 서버 쪽
// serveConn이 영원히 반환되지 않습니다.
func (s *Server) Close() error {
	if s.ln == nil {
		return nil
	}
	err := s.ln.Close()

	s.mu.Lock()
	s.closing = true
	conns := make([]net.Conn, 0, len(s.conns))
	for c := range s.conns {
		conns = append(conns, c)
	}
	s.conns = nil
	s.mu.Unlock()

	for _, c := range conns {
		_ = c.Close()
	}

	s.wg.Wait()
	return err
}

func (s *Server) handleConn(tc *tap.Conn) {
	if !s.trackConn(tc) {
		_ = tc.Close()
		return
	}
	defer func() {
		s.untrackConn(tc)
		_ = tc.Close()
	}()

	tlsConn := tls.Server(tc, &tls.Config{
		Certificates: []tls.Certificate{s.Cert},
		// h2를 먼저 광고해야 브라우저가 HTTP/2로 붙습니다.
		// HTTP/2 프레임 지문도 재려면 실제로 h2로 붙어야 하기 때문입니다.
		NextProtos: s.alpn(),

		// 세션 티켓을 발급하지 않습니다. 계측기가 흔들리지 않으려면
		// 모든 연결이 같은 조건이어야 합니다.
		//
		// # 왜 껐는가
		//
		// 페이지 한 번 여는 데 브라우저는 연결을 여럿 엽니다. 티켓을
		// 주면 두 번째부터 그 티켓으로 재개를 제안하고, 제안하는
		// ClientHello에는 확장이 하나 더 붙습니다. 서버가 실제로 받아
		// 주는지는 상관없습니다 — 지문은 ClientHello에서 나옵니다.
		// 실측에서 이렇게 갈렸습니다.
		//
		//	연결 1  t13d1516h2_8daaf6152771_806a8c22fdea   전체 핸드셰이크
		//	연결 2  t13d1517h2_8daaf6152771_a87ad97598a9   재개 제안
		//
		// 캡처는 "측정된 요청을 실어 온 연결" 하나만 기록하므로, 어느
		// 쪽이 잡히느냐가 운에 달립니다. macOS에서는 계속 첫 번째가
		// 잡혀 통과했고, 리눅스 러너에서는 세 번째가 잡혀 골든과
		// 어긋났습니다. 엔진은 멀쩡한데 계측기가 흔들린 것입니다.
		//
		// 재개된 ClientHello도 실재하는 지문이지만, 그것은 재려면
		// 축을 따로 세워 재야 합니다. 지금처럼 잡음으로 새어 들어오면
		// 판정을 믿을 수 없습니다.
		SessionTicketsDisabled: true,
	})

	if err := tlsConn.SetDeadline(time.Now().Add(s.HandshakeTimeout)); err != nil {
		return
	}
	if err := tlsConn.HandshakeContext(context.Background()); err != nil {
		s.Log.Debug("TLS 핸드셰이크 실패", "err", err, "remote", tc.RemoteAddr())
		return
	}
	// 핸드셰이크가 끝났으니 이후 읽기/쓰기에는 마감시한을 두지 않습니다.
	if err := tlsConn.SetDeadline(time.Time{}); err != nil {
		return
	}

	// 도청 버퍼에는 이제 ClientHello가 통째로 들어 있습니다.
	// 핸드셰이크가 성공했다는 건 곧 메시지가 완결되었다는 뜻입니다.
	net0 := &Network{RemoteAddr: tc.RemoteAddr().String(), ConnID: s.newConnID()}
	if info, err := clienthello.Parse(tc.Recorded()); err != nil {
		s.Log.Warn("ClientHello 파싱 실패", "err", err, "remote", tc.RemoteAddr())
	} else {
		net0.JA4 = ja4.Compute(info, ja4.TCP)
	}

	st := tlsConn.ConnectionState()
	net0.ALPN = st.NegotiatedProtocol
	net0.TLSVersion = st.Version
	net0.CipherName = tls.CipherSuiteName(st.CipherSuite)

	s.Log.Info("연결",
		"remote", net0.RemoteAddr,
		"ja4", net0.JA4.JA4,
		"alpn", net0.ALPN,
	)

	ctx := context.WithValue(context.Background(), ctxKey{}, net0)

	if st.NegotiatedProtocol == "h2" {
		// TLS 종단 이후에 한 번 더 도청합니다. HTTP/2 프레임은 암호화 안쪽에
		// 있으므로, ClientHello를 잡은 첫 번째 tap으로는 볼 수 없습니다.
		h2tap := tap.NewConn(tlsConn, h2TapLimit)
		ctx = context.WithValue(ctx, appTapKey{}, h2tap)

		(&http2.Server{}).ServeConn(
			&tlsTap{Conn: h2tap, state: tlsConn.ConnectionState},
			&http2.ServeConnOpts{Context: ctx, Handler: s.Handler},
		)
		return
	}
	// h1도 도청합니다. 헤더 순서와 대소문자가 지문인데, 그것은 평문
	// 바이트에만 있습니다 — http.Request의 맵은 순서를 잃습니다.
	//
	// tlsTap으로 감싸야 합니다. tap.Conn만 넘기면 http.Server가
	// ConnectionState를 못 찾아 r.TLS가 nil이 됩니다.
	h1tap := tap.NewConn(tlsConn, h2TapLimit)
	ctx = context.WithValue(ctx, appTapKey{}, h1tap)
	s.serveHTTP1(ctx, &tlsTap{Conn: h1tap, state: tlsConn.ConnectionState})
}

// alpn은 광고할 프로토콜 목록입니다.
func (s *Server) alpn() []string {
	if len(s.ALPN) > 0 {
		return s.ALPN
	}
	return []string{"h2", "http/1.1"}
}

// h2TapLimit은 HTTP/2 개시 시퀀스를 담기에 충분한 크기입니다.
// preface + SETTINGS + WINDOW_UPDATE + 첫 HEADERS면 보통 1KB 미만입니다.
const h2TapLimit = 64 * 1024

// tlsTap은 도청 소켓에 ConnectionState를 덧붙입니다.
//
// tap.Conn은 net.Conn 인터페이스를 임베드하므로 tls.Conn의 구체 메서드가
// 승격되지 않습니다. 이 메서드가 없으면 http2.Server가 연결을 평문으로 보고
// 핸들러의 r.TLS가 비게 됩니다.
type tlsTap struct {
	*tap.Conn
	state func() tls.ConnectionState
}

func (t *tlsTap) ConnectionState() tls.ConnectionState { return t.state() }

// appTapKey는 요청 컨텍스트에 애플리케이션 계층 도청 버퍼를 담기 위한
// 비공개 키입니다. h2와 h1 둘 다 씁니다.
type appTapKey struct{}

// h2TapFrom은 요청 컨텍스트에서 HTTP/2 도청 버퍼를 꺼냅니다.
// HTTP/1.1로 붙은 연결에서는 없습니다.
func appTapFrom(ctx context.Context) (*tap.Conn, bool) {
	t, ok := ctx.Value(appTapKey{}).(*tap.Conn)
	return t, ok
}

// serveHTTP1은 이미 TLS 종단된 연결 하나를 HTTP/1.1로 처리합니다.
// http.Server는 리스너를 요구하므로, 이 연결 하나만 내주는 리스너로 감쌉니다.
//
// 여기에는 함정이 하나 있습니다. http.Server.Serve는 리스너가 닫힐 때까지
// accept 루프를 돌기 때문에, 연결이 끝나도 스스로 반환하지 않습니다. 그러면
// handleConn이 끝나지 않고 Server.Close의 대기도 영원히 풀리지 않습니다.
// ConnState 콜백으로 연결이 닫히는 순간 리스너를 닫아 이 순환을 끊습니다.
func (s *Server) serveHTTP1(ctx context.Context, conn net.Conn) {
	ln := newSingleConnListener(conn)
	srv := &http.Server{
		Handler: s.Handler,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
		ConnState: func(_ net.Conn, state http.ConnState) {
			if state == http.StateClosed || state == http.StateHijacked {
				_ = ln.Close()
			}
		},
		// 클라이언트가 인사 없이 사라져도 결국 정리되도록 상한을 둡니다.
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       30 * time.Second,
	}
	_ = srv.Serve(ln)
}

// singleConnListener는 준비된 연결 하나만 Accept로 내주고, 그 뒤로는
// Close될 때까지 블록했다가 net.ErrClosed를 돌려줍니다.
type singleConnListener struct {
	mu   sync.Mutex
	conn net.Conn // 한 번 내주면 nil이 됩니다.
	addr net.Addr

	closeOnce sync.Once
	closed    chan struct{}
}

func newSingleConnListener(c net.Conn) *singleConnListener {
	return &singleConnListener{
		conn:   c,
		addr:   c.LocalAddr(),
		closed: make(chan struct{}),
	}
}

func (l *singleConnListener) Accept() (net.Conn, error) {
	l.mu.Lock()
	c := l.conn
	l.conn = nil
	l.mu.Unlock()

	if c != nil {
		return c, nil
	}
	<-l.closed
	return nil, net.ErrClosed
}

func (l *singleConnListener) Close() error {
	l.closeOnce.Do(func() { close(l.closed) })
	return nil
}

func (l *singleConnListener) Addr() net.Addr { return l.addr }
