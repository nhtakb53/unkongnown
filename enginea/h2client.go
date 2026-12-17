package enginea

import (
	"compress/flate"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// 왜 직접 HTTP/2를 쓰는가
//
// golang.org/x/net/http2의 Transport로는 1층 지문을 맞출 수 없습니다.
// 실측 결과 네 가지가 전부 어긋났습니다.
//
//	SETTINGS       골든 1:65536,2:0,4:6291456,6:262144
//	               Go   2:0,4:4194304,5:16384,6:10485760
//	WINDOW_UPDATE  골든 15663105          Go 1073741824
//	유사헤더 순서   골든 m,a,s,p           Go a,m,p,s
//	헤더 순서       골든 정해진 순서        Go 뒤섞임, priority 없음
//
// 셋 다 Transport 내부에 박혀 있어 바깥에서 바꿀 방법이 없습니다.
//
// 다만 프레임 코덱까지 새로 쓸 필요는 없습니다. http2.Framer는 공개
// API이고 프레임을 우리가 정한 내용과 순서로 써 줍니다. hpack.Encoder도
// WriteField를 부른 순서대로 인코딩합니다. 그 둘 위에 얇은 클라이언트만
// 얹으면 됩니다.

const clientPreface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"

// chromeSettings는 Chrome 151, 152, 154, 159가 보내는 SETTINGS입니다. 순서까지 지문입니다.
var chromeSettings = []http2.Setting{
	{ID: http2.SettingHeaderTableSize, Val: 65536},
	{ID: http2.SettingEnablePush, Val: 0},
	{ID: http2.SettingInitialWindowSize, Val: 6291456},
	{ID: http2.SettingMaxHeaderListSize, Val: 262144},
}

// chromeWindowUpdate는 Chrome이 개시 직후 보내는 연결 수준 증분입니다.
const chromeWindowUpdate uint32 = 15663105

// chromePseudoOrder는 유사헤더 전송 순서입니다 (m,a,s,p).
// Go의 http2는 a,m,p,s로 씁니다.
var chromePseudoOrder = []string{":method", ":authority", ":scheme", ":path"}

// chromeHeaderOrder는 일반 헤더 전송 순서입니다.
//
// 여기 없는 헤더는 이 목록 뒤에 호출자가 넣은 순서대로 붙습니다.
// 목록에 있으나 요청에 없는 헤더는 건너뜁니다.
var chromeHeaderOrder = []string{
	"sec-ch-ua",
	"sec-ch-ua-mobile",
	"sec-ch-ua-platform",
	"upgrade-insecure-requests",
	"user-agent",
	"accept",
	"sec-fetch-site",
	"sec-fetch-mode",
	"sec-fetch-user",
	"sec-fetch-dest",
	"referer",
	"accept-encoding",
	"accept-language",
	"cookie",
	"priority",
}

// h2Conn은 지문을 통제하는 최소 HTTP/2 클라이언트 연결입니다.
type h2Conn struct {
	conn   net.Conn
	framer *http2.Framer

	// wmu는 프레임 쓰기를 직렬화합니다. HEADERS는 CONTINUATION과 붙어
	// 있어야 하므로 중간에 다른 프레임이 끼면 프로토콜 위반입니다.
	wmu     sync.Mutex
	henc    *hpack.Encoder
	hbuf    strings.Builder
	maxFrag uint32

	mu       sync.Mutex
	nextID   uint32
	streams  map[uint32]*h2Stream
	closed   bool
	closeErr error

	done chan struct{}
}

// h2Stream은 진행 중인 요청 하나입니다.
//
// 본문을 채널이 아니라 버퍼로 받습니다. 채널로 받으면 호출자가 늦게
// 읽을 때 읽기 루프가 막히고, 그 루프는 연결 전체를 담당하므로 다른
// 스트림까지 함께 멈춥니다.
type h2Stream struct {
	id     uint32
	header chan []hpack.HeaderField
	fail   chan error
	end    chan struct{}
	once   sync.Once

	mu   sync.Mutex
	buf  []byte
	wake chan struct{} // 버퍼 1. 새 데이터가 왔다는 신호.
}

func newStream(id uint32) *h2Stream {
	return &h2Stream{
		id:     id,
		header: make(chan []hpack.HeaderField, 1),
		fail:   make(chan error, 1),
		end:    make(chan struct{}),
		wake:   make(chan struct{}, 1),
	}
}

func (s *h2Stream) finish() { s.once.Do(func() { close(s.end) }); s.signal() }

func (s *h2Stream) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// push는 도착한 데이터를 쌓습니다. 절대 막히지 않습니다.
func (s *h2Stream) push(b []byte) {
	s.mu.Lock()
	s.buf = append(s.buf, b...)
	s.mu.Unlock()
	s.signal()
}

// take는 쌓인 데이터를 최대 len(p)만큼 꺼냅니다.
func (s *h2Stream) take(p []byte) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	n := copy(p, s.buf)
	s.buf = s.buf[n:]
	return n
}

// newH2Conn은 개시 시퀀스를 보내고 읽기 루프를 띄웁니다.
func newH2Conn(c net.Conn) (*h2Conn, error) {
	h := &h2Conn{
		conn:    c,
		framer:  http2.NewFramer(c, c),
		nextID:  1,
		streams: map[uint32]*h2Stream{},
		maxFrag: 16384,
		done:    make(chan struct{}),
	}
	h.framer.SetMaxReadFrameSize(1 << 20)
	// 서버가 보내는 헤더는 프레이머가 풀어 주는 편이 간단합니다.
	h.framer.ReadMetaHeaders = hpack.NewDecoder(65536, nil)
	h.henc = hpack.NewEncoder(&h.hbuf)

	// 개시 순서가 지문입니다: preface → SETTINGS → WINDOW_UPDATE.
	if _, err := io.WriteString(c, clientPreface); err != nil {
		return nil, fmt.Errorf("enginea: preface: %w", err)
	}
	if err := h.framer.WriteSettings(chromeSettings...); err != nil {
		return nil, fmt.Errorf("enginea: SETTINGS: %w", err)
	}
	if err := h.framer.WriteWindowUpdate(0, chromeWindowUpdate); err != nil {
		return nil, fmt.Errorf("enginea: WINDOW_UPDATE: %w", err)
	}

	go h.readLoop()
	return h, nil
}

func (h *h2Conn) readLoop() {
	defer close(h.done)

	for {
		f, err := h.framer.ReadFrame()
		if err != nil {
			h.shutdown(err)
			return
		}
		if err := h.dispatch(f); err != nil {
			h.shutdown(err)
			return
		}
	}
}

func (h *h2Conn) dispatch(f http2.Frame) error {
	switch f := f.(type) {
	case *http2.SettingsFrame:
		if f.IsAck() {
			return nil
		}
		// 서버가 프레임 크기를 줄이면 따라야 합니다.
		if v, ok := f.Value(http2.SettingMaxFrameSize); ok && v >= 16384 {
			h.mu.Lock()
			h.maxFrag = v
			h.mu.Unlock()
		}
		h.wmu.Lock()
		err := h.framer.WriteSettingsAck()
		h.wmu.Unlock()
		return err

	case *http2.PingFrame:
		if f.IsAck() {
			return nil
		}
		h.wmu.Lock()
		err := h.framer.WritePing(true, f.Data)
		h.wmu.Unlock()
		return err

	case *http2.MetaHeadersFrame:
		s := h.stream(f.StreamID)
		if s == nil {
			return nil
		}
		select {
		case s.header <- f.Fields:
		default:
		}
		if f.StreamEnded() {
			h.closeStream(f.StreamID)
			s.finish()
		}

	case *http2.DataFrame:
		s := h.stream(f.StreamID)
		if s == nil {
			return nil
		}
		if n := len(f.Data()); n > 0 {
			// 복사해야 합니다. 프레이머의 버퍼는 다음 ReadFrame에서
			// 덮어씁니다.
			b := make([]byte, n)
			copy(b, f.Data())
			s.push(b)
			// 창은 여기서 돌려주지 않습니다. 받자마자 돌려주면 흐름
			// 제어가 무의미해져 서버가 무한정 밀어넣을 수 있습니다.
			// 호출자가 실제로 읽은 만큼만 돌려줍니다.
		}
		if f.StreamEnded() {
			h.closeStream(f.StreamID)
			s.finish()
		}

	case *http2.RSTStreamFrame:
		if s := h.stream(f.StreamID); s != nil {
			select {
			case s.fail <- fmt.Errorf("enginea: 스트림이 거부됨 (%v)", f.ErrCode):
			default:
			}
			h.closeStream(f.StreamID)
			s.finish()
		}

	case *http2.GoAwayFrame:
		return fmt.Errorf("enginea: 서버가 연결을 닫음 (%v)", f.ErrCode)
	}
	return nil
}

// maxFragment는 서버가 허용한 최대 프레임 크기입니다.
func (h *h2Conn) maxFragment() uint32 {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.maxFrag
}

func (h *h2Conn) stream(id uint32) *h2Stream {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.streams[id]
}

func (h *h2Conn) closeStream(id uint32) {
	h.mu.Lock()
	delete(h.streams, id)
	h.mu.Unlock()
}

// shutdown은 연결을 끝내고 대기 중인 스트림에 오류를 알립니다.
// 알리지 않으면 호출자가 영원히 기다립니다.
func (h *h2Conn) shutdown(err error) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		return
	}
	h.closed, h.closeErr = true, err
	streams := make([]*h2Stream, 0, len(h.streams))
	for _, s := range h.streams {
		streams = append(streams, s)
	}
	h.streams = map[uint32]*h2Stream{}
	h.mu.Unlock()

	for _, s := range streams {
		select {
		case s.fail <- err:
		default:
		}
		s.finish()
	}
	_ = h.conn.Close()
}

// Close는 연결을 닫습니다.
func (h *h2Conn) Close() error {
	h.shutdown(errors.New("enginea: 연결을 닫았습니다"))
	<-h.done
	return nil
}

// RoundTrip은 요청 하나를 보내고 응답을 돌려줍니다.
func (h *h2Conn) RoundTrip(req *http.Request) (*http.Response, error) {
	s, err := h.openStream(req)
	if err != nil {
		return nil, err
	}

	select {
	case fields := <-s.header:
		return h.buildResponse(req, s, fields)
	case err := <-s.fail:
		return nil, err
	case <-req.Context().Done():
		h.closeStream(s.id)
		return nil, req.Context().Err()
	case <-h.done:
		return nil, h.closeErr
	}
}

// openStream은 스트림 번호를 받아 HEADERS를 씁니다.
//
// # 번호 발급과 전송이 한 덩어리여야 합니다
//
// 번호를 먼저 받아 두고 나중에 쓰면, 동시 요청에서 3번이 1번보다 먼저
// 나갈 수 있습니다. HTTP/2는 새 스트림 번호가 계속 커져야 한다고
// 규정하므로 서버가 PROTOCOL_ERROR로 연결을 끊습니다. 실제로 겪었습니다.
//
// 그래서 쓰기 잠금을 먼저 잡고 그 안에서 번호를 발급합니다. 잠금 순서는
// 항상 wmu → mu입니다.
func (h *h2Conn) openStream(req *http.Request) (*h2Stream, error) {
	h.wmu.Lock()
	defer h.wmu.Unlock()

	h.mu.Lock()
	if h.closed {
		err := h.closeErr
		h.mu.Unlock()
		return nil, err
	}
	id := h.nextID
	h.nextID += 2
	s := newStream(id)
	h.streams[id] = s
	h.mu.Unlock()

	if err := h.writeRequest(s, req); err != nil {
		h.closeStream(id)
		return nil, err
	}
	return s, nil
}

// writeRequest는 HEADERS 프레임을 정해진 순서로 씁니다.
//
// 순서가 전부입니다. hpack.Encoder는 WriteField를 부른 순서대로
// 인코딩하므로, 부르는 순서가 곧 전송 순서입니다.
//
// 호출자가 wmu를 쥐고 있어야 합니다.
func (h *h2Conn) writeRequest(s *h2Stream, req *http.Request) error {
	h.hbuf.Reset()

	path := req.URL.RequestURI()
	if path == "" {
		path = "/"
	}
	pseudo := map[string]string{
		":method":    req.Method,
		":authority": authorityOf(req),
		":scheme":    "https",
		":path":      path,
	}
	for _, name := range chromePseudoOrder {
		h.henc.WriteField(hpack.HeaderField{Name: name, Value: pseudo[name]})
	}

	// 일반 헤더: 정해진 순서 먼저, 나머지는 그 뒤에.
	written := map[string]bool{}
	for _, name := range chromeHeaderOrder {
		for _, v := range req.Header.Values(name) {
			h.henc.WriteField(hpack.HeaderField{Name: name, Value: v})
		}
		written[name] = true
	}
	for name, values := range req.Header {
		lower := strings.ToLower(name)
		if written[lower] || isHopByHop(lower) {
			continue
		}
		for _, v := range values {
			h.henc.WriteField(hpack.HeaderField{Name: lower, Value: v})
		}
	}

	block := []byte(h.hbuf.String())
	hasBody := req.Body != nil && req.Body != http.NoBody

	if err := h.writeHeaderBlock(s.id, block, !hasBody); err != nil {
		return err
	}
	if !hasBody {
		return nil
	}
	return h.writeBody(s.id, req.Body)
}

// writeBody는 요청 본문을 DATA 프레임으로 보냅니다.
//
// 이미 wmu를 쥔 채로 불립니다. HEADERS와 DATA 사이에 다른 스트림의
// 프레임이 끼는 것은 허용되지만, 여기서는 순서를 단순하게 유지합니다.
func (h *h2Conn) writeBody(id uint32, body io.ReadCloser) error {
	defer body.Close()

	max := int(h.maxFragment())

	buf := make([]byte, max)
	for {
		n, err := body.Read(buf)
		if n > 0 {
			if werr := h.framer.WriteData(id, false, buf[:n]); werr != nil {
				return fmt.Errorf("enginea: DATA: %w", werr)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return fmt.Errorf("enginea: 요청 본문 읽기: %w", err)
		}
	}
	if err := h.framer.WriteData(id, true, nil); err != nil {
		return fmt.Errorf("enginea: DATA(끝): %w", err)
	}
	return nil
}

// writeHeaderBlock은 필요하면 CONTINUATION으로 쪼개 씁니다.
// 호출자가 wmu를 쥐고 있어야 합니다.
func (h *h2Conn) writeHeaderBlock(id uint32, block []byte, endStream bool) error {
	max := int(h.maxFragment())

	first, rest := block, []byte(nil)
	if len(block) > max {
		first, rest = block[:max], block[max:]
	}

	err := h.framer.WriteHeaders(http2.HeadersFrameParam{
		StreamID:      id,
		BlockFragment: first,
		EndStream:     endStream,
		EndHeaders:    len(rest) == 0,
	})
	if err != nil {
		return fmt.Errorf("enginea: HEADERS: %w", err)
	}

	for len(rest) > 0 {
		chunk := rest
		if len(chunk) > max {
			chunk = chunk[:max]
		}
		rest = rest[len(chunk):]
		if err := h.framer.WriteContinuation(id, len(rest) == 0, chunk); err != nil {
			return fmt.Errorf("enginea: CONTINUATION: %w", err)
		}
	}
	return nil
}

// isHopByHop은 HTTP/2에서 보내면 안 되는 헤더를 걸러냅니다.
// 보내면 서버가 연결을 끊습니다.
func isHopByHop(name string) bool {
	switch name {
	case "connection", "keep-alive", "proxy-connection",
		"transfer-encoding", "upgrade", "host":
		return true
	}
	return false
}

func authorityOf(req *http.Request) string {
	if req.Host != "" {
		return req.Host
	}
	return req.URL.Host
}

func (h *h2Conn) buildResponse(req *http.Request, s *h2Stream, fields []hpack.HeaderField) (*http.Response, error) {
	resp := &http.Response{
		Proto:      "HTTP/2.0",
		ProtoMajor: 2,
		Header:     http.Header{},
		Request:    req,
	}
	for _, f := range fields {
		if f.Name == ":status" {
			code, err := strconv.Atoi(f.Value)
			if err != nil {
				return nil, fmt.Errorf("enginea: 잘못된 :status %q", f.Value)
			}
			resp.StatusCode = code
			resp.Status = f.Value + " " + http.StatusText(code)
			continue
		}
		if strings.HasPrefix(f.Name, ":") {
			continue
		}
		resp.Header.Add(f.Name, f.Value)
	}
	raw := &h2Body{stream: s, conn: h}
	body, err := decompress(resp.Header.Get("Content-Encoding"), raw)
	if err != nil {
		return nil, err
	}
	resp.Body = body
	return resp, nil
}

// decompress는 Content-Encoding에 맞춰 본문을 풉니다.
//
// Chrome처럼 gzip·deflate·br·zstd를 광고하므로 전부 풀 수 있어야 합니다.
// 광고만 하고 못 풀면 호출자가 압축된 바이트를 받아 조용히 깨집니다.
// net/http의 Transport는 자기가 붙인 gzip만 자동으로 풀어 주는데,
// 우리는 헤더를 직접 붙이고 RoundTripper도 우리 것이라 해당이 없습니다.
func decompress(encoding string, raw io.ReadCloser) (io.ReadCloser, error) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return raw, nil

	case "gzip":
		zr, err := gzip.NewReader(raw)
		if err != nil {
			raw.Close()
			return nil, fmt.Errorf("enginea: gzip: %w", err)
		}
		return &wrappedBody{Reader: zr, closers: []io.Closer{zr, raw}}, nil

	case "deflate":
		fr := flate.NewReader(raw)
		return &wrappedBody{Reader: fr, closers: []io.Closer{fr, raw}}, nil

	case "br":
		return &wrappedBody{
			Reader:  brotli.NewReader(raw),
			closers: []io.Closer{raw},
		}, nil

	case "zstd":
		zr, err := zstd.NewReader(raw)
		if err != nil {
			raw.Close()
			return nil, fmt.Errorf("enginea: zstd: %w", err)
		}
		return &wrappedBody{
			Reader:  zr,
			closers: []io.Closer{closerFunc(func() error { zr.Close(); return nil }), raw},
		}, nil

	default:
		// 모르는 인코딩은 그대로 넘깁니다. 조용히 깨진 바이트를 주느니
		// 호출자가 헤더를 보고 판단하게 두는 편이 낫습니다.
		return raw, nil
	}
}

// wrappedBody는 압축 해제기와 원본을 함께 닫습니다.
type wrappedBody struct {
	io.Reader
	closers []io.Closer
}

func (w *wrappedBody) Close() error {
	var first error
	for _, c := range w.closers {
		if err := c.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

// h2Body는 DATA 프레임을 io.ReadCloser로 내줍니다.
type h2Body struct {
	stream *h2Stream
	conn   *h2Conn
	err    error
}

func (b *h2Body) Read(p []byte) (int, error) {
	if len(p) == 0 {
		return 0, nil
	}
	for {
		if n := b.stream.take(p); n > 0 {
			// 호출자가 실제로 소비한 만큼 창을 돌려줍니다.
			b.conn.returnWindow(b.stream.id, uint32(n))
			return n, nil
		}
		if b.err != nil {
			return 0, b.err
		}

		select {
		case err := <-b.stream.fail:
			b.err = err
			return 0, err
		case <-b.stream.wake:
			// 새 데이터이거나 종료 신호입니다. 위에서 다시 확인합니다.
		case <-b.stream.end:
			// 끝났습니다. 남은 것을 다 준 뒤에 EOF입니다.
			if n := b.stream.take(p); n > 0 {
				b.conn.returnWindow(b.stream.id, uint32(n))
				return n, nil
			}
			b.err = io.EOF
			return 0, io.EOF
		}
	}
}

func (b *h2Body) Close() error {
	b.stream.finish()
	return nil
}

// returnWindow는 소비한 만큼 흐름 제어 창을 돌려줍니다.
//
// 연결 수준과 스트림 수준 둘 다 돌려줘야 합니다. 하나만 하면 큰
// 응답에서 중간에 멈춥니다.
func (h *h2Conn) returnWindow(streamID uint32, n uint32) {
	if n == 0 {
		return
	}
	h.wmu.Lock()
	defer h.wmu.Unlock()
	_ = h.framer.WriteWindowUpdate(0, n)
	_ = h.framer.WriteWindowUpdate(streamID, n)
}

// h2RoundTripper는 uTLS 연결 위에 h2Conn을 얹습니다.
type h2RoundTripper struct {
	dial func(ctx context.Context, addr string) (net.Conn, error)

	mu    sync.Mutex
	conns map[string]*h2Conn
}

func newH2RoundTripper(dial func(context.Context, string) (net.Conn, error)) *h2RoundTripper {
	return &h2RoundTripper{dial: dial, conns: map[string]*h2Conn{}}
}

func (t *h2RoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	addr := addrOf(req.URL)

	// 연결을 돌려씁니다. 요청마다 새로 맺으면 세션 축에서 바로 티가 납니다.
	for attempt := range 2 {
		h, err := t.get(req.Context(), addr)
		if err != nil {
			return nil, err
		}
		resp, err := h.RoundTrip(req)
		if err == nil {
			return resp, nil
		}
		// 재사용하려던 연결이 이미 죽었을 수 있습니다. 한 번만 다시 맺습니다.
		t.drop(addr, h)
		if attempt == 1 || req.Context().Err() != nil {
			return nil, err
		}
	}
	return nil, errors.New("enginea: 요청 실패")
}

func (t *h2RoundTripper) get(ctx context.Context, addr string) (*h2Conn, error) {
	t.mu.Lock()
	if h, ok := t.conns[addr]; ok {
		select {
		case <-h.done:
			delete(t.conns, addr)
		default:
			t.mu.Unlock()
			return h, nil
		}
	}
	t.mu.Unlock()

	c, err := t.dial(ctx, addr)
	if err != nil {
		return nil, err
	}
	h, err := newH2Conn(c)
	if err != nil {
		c.Close()
		return nil, err
	}

	t.mu.Lock()
	// 경합으로 둘이 동시에 맺었으면 먼저 들어간 쪽을 씁니다.
	if existing, ok := t.conns[addr]; ok {
		t.mu.Unlock()
		_ = h.Close()
		return existing, nil
	}
	t.conns[addr] = h
	t.mu.Unlock()
	return h, nil
}

func (t *h2RoundTripper) drop(addr string, h *h2Conn) {
	t.mu.Lock()
	if t.conns[addr] == h {
		delete(t.conns, addr)
	}
	t.mu.Unlock()
	_ = h.Close()
}

func (t *h2RoundTripper) closeIdle() {
	t.mu.Lock()
	conns := t.conns
	t.conns = map[string]*h2Conn{}
	t.mu.Unlock()

	for _, h := range conns {
		_ = h.Close()
	}
}
