// Package tap은 net.Conn을 감싸서 연결 초반의 바이트를 복사해 두는 도청 소켓을 제공합니다.
//
// TLS 핸드셰이크의 첫 메시지(ClientHello)는 아직 암호화 키가 협상되기 전이라
// 소켓 위에 평문으로 흐릅니다. tap.Conn을 tls.Server() 아래에 끼워 넣으면
// TLS 라이브러리는 평소대로 동작하면서, 우리는 그 원본 바이트를 손에 넣을 수 있습니다.
//
//	net.Conn  ──▶  tap.Conn  ──▶  tls.Server
//	               (여기서 복사)
package tap

import (
	"net"
	"sync"
)

// DefaultLimit는 연결당 복사해 둘 바이트 수의 기본 상한입니다.
//
// Chrome의 ClientHello는 post-quantum 키 공유(X25519MLKEM768) 때문에
// 2KB를 넘어섰습니다. 여유를 두되, 연결마다 잡히는 메모리라 무한정 늘리지는 않습니다.
const DefaultLimit = 16 * 1024

// Conn은 net.Conn을 감싸서 처음 Limit 바이트까지의 수신 데이터를 복사해 둡니다.
// 상한에 닿으면 복사를 멈추고 이후로는 순수한 통과 소켓으로 동작합니다.
type Conn struct {
	net.Conn

	limit int

	mu  sync.Mutex
	buf []byte
}

// NewConn은 c를 감싸는 도청 소켓을 만듭니다. limit이 0 이하면 DefaultLimit을 씁니다.
func NewConn(c net.Conn, limit int) *Conn {
	if limit <= 0 {
		limit = DefaultLimit
	}
	return &Conn{Conn: c, limit: limit}
}

// Read는 아래 소켓에서 읽은 내용을 그대로 돌려주면서, 사본을 내부 버퍼에 쌓습니다.
func (c *Conn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.record(p[:n])
	}
	return n, err
}

func (c *Conn) record(b []byte) {
	c.mu.Lock()
	defer c.mu.Unlock()

	room := c.limit - len(c.buf)
	if room <= 0 {
		return
	}
	if len(b) > room {
		b = b[:room]
	}
	c.buf = append(c.buf, b...)
}

// Recorded는 지금까지 복사해 둔 수신 바이트의 스냅샷을 돌려줍니다.
func (c *Conn) Recorded() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()

	out := make([]byte, len(c.buf))
	copy(out, c.buf)
	return out
}

// Reset은 복사본을 비웁니다.
//
// TLS 핸드셰이크가 끝난 뒤 호출하면, 같은 Conn으로 이번에는
// 복호화된 상위 계층(HTTP/2 프레임) 바이트를 새로 모을 수 있습니다.
func (c *Conn) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.buf = nil
}

// Listener는 Accept()가 돌려주는 모든 연결을 Conn으로 감싸는 net.Listener입니다.
type Listener struct {
	net.Listener
	Limit int
}

// Accept는 도청 소켓으로 감싼 연결을 돌려줍니다.
// 반환 타입은 net.Conn이지만 실제 동적 타입은 항상 *tap.Conn입니다.
func (l *Listener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	return NewConn(c, l.Limit), nil
}
