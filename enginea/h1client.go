package enginea

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

// HTTP/1.1 경로.
//
// # 왜 필요한가
//
// 처음에는 h2로 협상되지 않으면 오류를 냈습니다. 조용히 떨어지면 1층
// 지문이 통째로 달라진 채 성공한 척하게 되기 때문입니다. 판단 자체는
// 맞았지만, 결과적으로 h1만 쓰는 사이트에는 요청 한 번도 못 보냈습니다.
//
// 실측해 보니 그게 작은 구멍이 아니었습니다. 17곳 중 5곳(29%)이 h1이고,
// 그 다섯이 전부 국내의 오래된 사이트였습니다.
//
// # h1의 지문은 무엇인가
//
// h2와 다릅니다. h2는 HPACK이 헤더 이름을 소문자로 강제하지만 h1은
// 평문이라 대소문자가 그대로 나갑니다. 그리고 Chrome은 섞어 씁니다.
//
//	Host, Connection, sec-ch-ua, sec-ch-ua-mobile, sec-ch-ua-platform,
//	Upgrade-Insecure-Requests, User-Agent, Accept, Sec-Fetch-Site,
//	Sec-Fetch-Mode, Sec-Fetch-User, Sec-Fetch-Dest,
//	Accept-Encoding, Accept-Language
//
// sec-ch-ua 셋만 소문자이고 나머지는 표준형입니다. 클라이언트 힌트가
// 나중에 추가되면서 h2의 소문자 관례를 그대로 가져온 것으로 보입니다.
//
// Go의 net/http로는 맞출 수 없습니다. 헤더 이름을 정규화해서 전부
// 표준형으로 만들고 순서도 알파벳으로 정렬합니다. 실측한 대조군은
// 헤더 5개에 표준형이었습니다. Chrome의 14개와 전혀 다릅니다.
//
// 그래서 요청은 직접 씁니다. 응답은 http.ReadResponse가 읽습니다.
// 청크 인코딩과 연결 유지 판단까지 정확히 해 주므로 새로 쓸 이유가
// 없습니다. 지문은 우리가 보내는 쪽에만 있습니다.

// chromeH1Order는 Chrome이 h1에서 헤더를 보내는 순서와 대소문자입니다.
//
// Host는 여기 없습니다. 요청 줄 바로 다음에 우리가 직접 씁니다.
var chromeH1Order = []string{
	"Connection",
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-platform",
	"Upgrade-Insecure-Requests",
	"User-Agent",
	"Accept",
	"Sec-Fetch-Site",
	"Sec-Fetch-Mode",
	"Sec-Fetch-User",
	"Sec-Fetch-Dest",
	"Referer",
	"Accept-Encoding",
	"Accept-Language",
	"Cookie",
}

// h1Conn은 지문을 통제하는 HTTP/1.1 연결입니다.
//
// h2와 달리 한 번에 요청 하나만 처리합니다. 파이프라이닝은 브라우저도
// 쓰지 않으므로 흉내 낼 이유가 없습니다.
type h1Conn struct {
	conn net.Conn
	br   *bufio.Reader

	mu     sync.Mutex
	closed bool
	busy   bool
}

func newH1Conn(c net.Conn) *h1Conn {
	return &h1Conn{conn: c, br: bufio.NewReader(c)}
}

func (h *h1Conn) Close() error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed {
		return nil
	}
	h.closed = true
	return h.conn.Close()
}

// acquire는 이 연결을 쓸 수 있으면 잡습니다.
//
// 한 번에 하나만 쓰므로, 쓰는 중이거나 닫혔으면 실패합니다. 호출자는
// 새 연결을 맺습니다.
func (h *h1Conn) acquire() bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closed || h.busy {
		return false
	}
	h.busy = true
	return true
}

func (h *h1Conn) release() {
	h.mu.Lock()
	h.busy = false
	h.mu.Unlock()
}

// RoundTrip은 요청을 보내고 응답을 돌려줍니다.
func (h *h1Conn) RoundTrip(req *http.Request) (*http.Response, error) {
	if err := h.writeRequest(req); err != nil {
		h.Close()
		return nil, err
	}

	resp, err := http.ReadResponse(h.br, req)
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("enginea: 응답 읽기: %w", err)
	}

	// 본문을 다 읽어야 연결을 돌려쓸 수 있습니다. 닫을 때 정리합니다.
	raw := &h1Body{ReadCloser: resp.Body, conn: h, close: resp.Close}

	// 압축은 h2와 똑같이 풀어야 합니다. 여기서 빠뜨리면 h1 사이트에서만
	// 호출자가 압축된 바이트를 받습니다. 광고는 gzip·br·zstd를 다
	// 한다고 해 놓고서 말입니다.
	body, err := decompress(resp.Header.Get("Content-Encoding"), raw)
	if err != nil {
		return nil, err
	}
	resp.Body = body
	return resp, nil
}

// writeRequest는 요청을 Chrome 순서와 대소문자로 씁니다.
//
// net/http의 Request.Write를 쓰지 않습니다. 그쪽은 헤더 이름을
// 정규화하고 순서를 알파벳으로 정렬해서, 지문이 통째로 달라집니다.
func (h *h1Conn) writeRequest(req *http.Request) error {
	var b strings.Builder

	path := req.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	fmt.Fprintf(&b, "%s %s HTTP/1.1\r\n", req.Method, path)

	// Host는 요청 줄 바로 다음입니다. Chrome이 그렇게 보냅니다.
	fmt.Fprintf(&b, "Host: %s\r\n", authorityOf(req))

	written := map[string]bool{"host": true}
	for _, name := range chromeH1Order {
		lower := strings.ToLower(name)
		written[lower] = true
		for _, v := range req.Header.Values(name) {
			// 이름은 우리 목록의 철자 그대로 씁니다. req.Header는
			// 키를 정규화해 두므로 거기서 가져오면 대소문자를 잃습니다.
			fmt.Fprintf(&b, "%s: %s\r\n", name, v)
		}
	}
	// 목록에 없는 헤더는 뒤에 붙입니다.
	for name, values := range req.Header {
		lower := strings.ToLower(name)
		if written[lower] || isHopByHop(lower) {
			continue
		}
		for _, v := range values {
			fmt.Fprintf(&b, "%s: %s\r\n", name, v)
		}
	}

	// 본문이 있으면 길이를 알려야 합니다. 청크는 브라우저가 폼 전송에
	// 쓰지 않으므로 흉내 내지 않습니다.
	var body []byte
	if req.Body != nil && req.Body != http.NoBody {
		var err error
		body, err = io.ReadAll(req.Body)
		req.Body.Close()
		if err != nil {
			return fmt.Errorf("enginea: 요청 본문 읽기: %w", err)
		}
		if req.Header.Get("Content-Length") == "" {
			fmt.Fprintf(&b, "Content-Length: %d\r\n", len(body))
		}
	}
	b.WriteString("\r\n")

	if _, err := io.WriteString(h.conn, b.String()); err != nil {
		return fmt.Errorf("enginea: 요청 쓰기: %w", err)
	}
	if len(body) > 0 {
		if _, err := h.conn.Write(body); err != nil {
			return fmt.Errorf("enginea: 본문 쓰기: %w", err)
		}
	}
	return nil
}

// drainLimit은 연결을 살리려고 버려 줄 최대 바이트입니다.
//
// 남은 본문을 비워야 연결을 돌려쓸 수 있는데, 그 값이 크면 비우는 것이
// 더 비쌉니다. 이 안에 끝나면 살리고 아니면 끊습니다.
const drainLimit = 1 << 20

// h1Body는 본문을 다 읽었을 때 연결을 놓아줍니다.
//
// 다 읽지 않으면 다음 응답이 앞 본문의 나머지부터 읽게 되어 어긋납니다.
//
// # 왜 상한을 두고 비우는가
//
// net/http의 본문은 Close에서 남은 것을 *무한정* 비웁니다. 로컬에서
// 8MB를 버려도 5ms라 안 보이지만, 느린 원격에서 큰 파일을 중간에
// 포기하면 그만큼 매달립니다. 연결 하나 살리자고 치를 값이 아닙니다.
//
// Content-Length로 판단하려 했다가 실패했습니다. 청크 인코딩이면 길이를
// 모르는데, 그것을 전부 "끊기"로 처리하니 작은 응답까지 연결을 버렸습니다.
// 그래서 길이를 묻지 않고 상한까지 읽어 봅니다. 그 안에 끝나면 살리고
// 아니면 끊습니다. 청크든 아니든 똑같이 동작합니다.
type h1Body struct {
	io.ReadCloser
	conn  *h1Conn
	close bool // 서버가 Connection: close를 보냈는가

	once sync.Once
}

func (b *h1Body) Close() error {
	var err error
	b.once.Do(func() {
		if b.close {
			_ = b.ReadCloser.Close()
			b.conn.Close()
			return
		}

		// 상한보다 하나 더 읽어 봅니다. EOF가 먼저 오면 다 비운 것입니다.
		n, cerr := io.CopyN(io.Discard, b.ReadCloser, drainLimit+1)
		if cerr == io.EOF && n <= drainLimit {
			err = b.ReadCloser.Close()
			b.conn.release()
			return
		}

		// 아직 남았습니다. 연결을 먼저 끊어야 밑에 있는 Close가 남은
		// 것을 무한정 읽지 않습니다.
		b.conn.Close()
		_ = b.ReadCloser.Close()
	})
	return err
}

// h1Transport는 호스트마다 h1 연결을 하나 유지합니다.
type h1Transport struct {
	mu    sync.Mutex
	conns map[string]*h1Conn
}

func newH1Transport() *h1Transport {
	return &h1Transport{conns: map[string]*h1Conn{}}
}

// get은 쓸 수 있는 연결을 돌려줍니다. 없으면 dial로 새로 맺습니다.
func (t *h1Transport) get(addr string, dial func() (net.Conn, error)) (*h1Conn, error) {
	t.mu.Lock()
	if h, ok := t.conns[addr]; ok {
		if h.acquire() {
			t.mu.Unlock()
			return h, nil
		}
		// 쓰는 중이거나 죽었습니다. 새로 맺습니다.
		delete(t.conns, addr)
	}
	t.mu.Unlock()

	c, err := dial()
	if err != nil {
		return nil, err
	}
	h := newH1Conn(c)
	h.acquire()

	t.mu.Lock()
	t.conns[addr] = h
	t.mu.Unlock()
	return h, nil
}

// adopt는 이미 맺어 둔 연결을 받아 씁니다.
//
// 프로토콜을 알아보려고 붙은 연결을 버리지 않기 위해서입니다. 버리면
// 요청마다 두 번 붙게 되고, 그것 자체가 세션 축의 신호가 됩니다.
func (t *h1Transport) adopt(addr string, c net.Conn) {
	h := newH1Conn(c)

	t.mu.Lock()
	defer t.mu.Unlock()
	if old, ok := t.conns[addr]; ok {
		_ = old.Close()
	}
	t.conns[addr] = h
}

func (t *h1Transport) closeIdle() {
	t.mu.Lock()
	conns := t.conns
	t.conns = map[string]*h1Conn{}
	t.mu.Unlock()

	for _, h := range conns {
		_ = h.Close()
	}
}
