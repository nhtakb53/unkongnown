// Package cdp는 Chrome DevTools Protocol의 최소 클라이언트입니다.
//
// 프로토콜은 WebSocket 위의 JSON 메시지 교환입니다.
//
//	요청   {"id":1, "sessionId":"…", "method":"Runtime.enable", "params":{}}
//	응답   {"id":1, "result":{…}}  또는  {"id":1, "error":{…}}
//	이벤트 {"method":"…", "params":{…}}        ← id가 없음
//
// id로 요청과 응답을 짝짓고, id가 없는 메시지는 이벤트입니다.
//
// 이 패키지는 도메인별 바인딩을 제공하지 않습니다. 메서드 이름을 문자열로
// 받는 얇은 계층이며, 타입 있는 바인딩은 CDP 명세 JSON에서 생성할 예정입니다.
//
// # 스텔스 관점의 주의
//
// Runtime 도메인을 켜는 순간(Runtime.enable) V8 인스펙터가 console 인자를
// 직렬화하기 시작하고, 그 부작용은 페이지의 JS에서 관측 가능합니다. 이 패키지는
// 어떤 도메인도 자동으로 켜지 않습니다 — 무엇을 켤지는 호출자가 정합니다.
package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"

	"github.com/coder/websocket"
)

// readLimit은 한 메시지의 최대 크기입니다.
// CDP는 스크린샷이나 힙 스냅샷처럼 큰 페이로드를 실어 나릅니다.
const readLimit = 64 << 20

// Error는 브라우저가 돌려준 프로토콜 오류입니다.
type Error struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *Error) Error() string {
	if e.Data != "" {
		return fmt.Sprintf("cdp: %s (%d): %s", e.Message, e.Code, e.Data)
	}
	return fmt.Sprintf("cdp: %s (%d)", e.Message, e.Code)
}

// Event는 브라우저가 보낸 알림입니다.
type Event struct {
	Method    string
	SessionID string
	Params    json.RawMessage
}

// message는 오가는 JSON의 공통 형태입니다.
type message struct {
	ID        int64           `json:"id,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *Error          `json:"error,omitempty"`
}

// ErrForbidden은 금지된 메서드를 호출했다는 뜻입니다.
var ErrForbidden = errors.New("cdp: 금지된 메서드")

// Conn은 브라우저와의 CDP 연결입니다. 여러 goroutine에서 안전합니다.
type Conn struct {
	ws *websocket.Conn

	// 쓰기는 직렬화해야 합니다. WebSocket 프레임이 섞이면 안 됩니다.
	writeMu sync.Mutex

	mu        sync.Mutex
	nextID    int64
	pending   map[int64]chan *message
	subs      map[*subscription]struct{}
	forbidden map[string]string // 메서드 → 금지 사유
	closed    bool

	done chan struct{}

	closeOnce sync.Once
	readErr   error
}

// subscription은 특정 메서드의 이벤트를 받는 구독입니다.
type subscription struct {
	methods map[string]bool // 비어 있으면 전체 구독
	ch      chan Event
}

// Forbid는 지정한 메서드의 호출을 연결 수준에서 막습니다.
//
// 규칙을 주석으로만 두면 언젠가 누군가 어깁니다. 스텔스에 치명적인 호출
// (대표적으로 Runtime.enable)은 여기 등록해서 코드 경로 자체를 막습니다.
// reason은 오류 메시지에 실려 왜 막혔는지 알려줍니다.
func (c *Conn) Forbid(reason string, methods ...string) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.forbidden == nil {
		c.forbidden = make(map[string]string, len(methods))
	}
	for _, m := range methods {
		c.forbidden[m] = reason
	}
}

// Subscribe는 지정한 메서드의 이벤트를 받는 채널을 돌려줍니다.
// methods가 비어 있으면 모든 이벤트를 받습니다.
//
// 반환된 취소 함수를 반드시 호출해야 구독이 정리됩니다. 채널 버퍼가 차면
// 이후 이벤트는 버려지므로, 놓치면 안 되는 쪽이 꾸준히 읽어야 합니다.
func (c *Conn) Subscribe(methods ...string) (<-chan Event, func()) {
	set := make(map[string]bool, len(methods))
	for _, m := range methods {
		set[m] = true
	}
	sub := &subscription{methods: set, ch: make(chan Event, 64)}

	c.mu.Lock()
	if c.subs == nil {
		c.subs = make(map[*subscription]struct{})
	}
	c.subs[sub] = struct{}{}
	c.mu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			c.mu.Lock()
			delete(c.subs, sub)
			c.mu.Unlock()
			close(sub.ch)
		})
	}
	return sub.ch, cancel
}

// wants는 구독이 이 메서드에 관심 있는지 판단합니다.
func (s *subscription) wants(method string) bool {
	return len(s.methods) == 0 || s.methods[method]
}

// Dial은 CDP WebSocket 엔드포인트에 연결합니다.
//
// wsURL은 브라우저 수준(ws://…/devtools/browser/…) 또는
// 페이지 수준(ws://…/devtools/page/…) 엔드포인트입니다.
func Dial(ctx context.Context, wsURL string) (*Conn, error) {
	// Chrome의 디버깅 엔드포인트는 DNS 리바인딩 방어로 Origin 헤더가 붙은
	// 연결을 거부합니다. coder/websocket은 기본적으로 Origin을 보내지 않습니다.
	ws, _, err := websocket.Dial(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("cdp: 연결 %s: %w", wsURL, err)
	}
	ws.SetReadLimit(readLimit)

	c := &Conn{
		ws:      ws,
		pending: make(map[int64]chan *message),
		subs:    make(map[*subscription]struct{}),
		done:    make(chan struct{}),
	}
	go c.readLoop()
	return c, nil
}

// Call은 메서드를 호출하고 응답을 기다립니다.
//
// sessionID가 비어 있으면 브라우저 수준 호출이고, 값이 있으면 그 세션
// (보통 페이지 타깃)에 대한 호출입니다. result가 nil이 아니면 결과를
// 그쪽으로 언마샬합니다.
func (c *Conn) Call(ctx context.Context, sessionID, method string, params, result any) error {
	if err := c.checkAllowed(method); err != nil {
		return err
	}

	var raw json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("cdp: %s 파라미터 직렬화: %w", method, err)
		}
		raw = b
	}

	id, ch, err := c.register()
	if err != nil {
		return err
	}
	defer c.unregister(id)

	req := message{ID: id, SessionID: sessionID, Method: method, Params: raw}
	if err := c.write(ctx, &req); err != nil {
		return err
	}

	select {
	case msg := <-ch:
		if msg.Error != nil {
			return fmt.Errorf("%s: %w", method, msg.Error)
		}
		if result != nil && len(msg.Result) > 0 {
			if err := json.Unmarshal(msg.Result, result); err != nil {
				return fmt.Errorf("cdp: %s 결과 파싱: %w", method, err)
			}
		}
		return nil

	case <-c.done:
		if c.readErr != nil {
			return fmt.Errorf("cdp: %s 중 연결 종료: %w", method, c.readErr)
		}
		return fmt.Errorf("cdp: %s 중 연결 종료", method)

	case <-ctx.Done():
		return fmt.Errorf("cdp: %s: %w", method, ctx.Err())
	}
}

// checkAllowed는 금지 목록에 걸리는지 봅니다.
func (c *Conn) checkAllowed(method string) error {
	c.mu.Lock()
	reason, blocked := c.forbidden[method]
	c.mu.Unlock()

	if blocked {
		return fmt.Errorf("%w %s: %s", ErrForbidden, method, reason)
	}
	return nil
}

func (c *Conn) register() (int64, chan *message, error) {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.closed {
		return 0, nil, errors.New("cdp: 연결이 닫혔음")
	}
	c.nextID++
	id := c.nextID
	ch := make(chan *message, 1)
	c.pending[id] = ch
	return id, ch, nil
}

func (c *Conn) unregister(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *Conn) write(ctx context.Context, m *message) error {
	b, err := json.Marshal(m)
	if err != nil {
		return fmt.Errorf("cdp: 요청 직렬화: %w", err)
	}

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if err := c.ws.Write(ctx, websocket.MessageText, b); err != nil {
		return fmt.Errorf("cdp: 전송: %w", err)
	}
	return nil
}

func (c *Conn) readLoop() {
	defer c.finish()

	for {
		_, data, err := c.ws.Read(context.Background())
		if err != nil {
			c.readErr = err
			return
		}

		var msg message
		if err := json.Unmarshal(data, &msg); err != nil {
			// 프로토콜을 해석할 수 없으면 더 진행해도 의미가 없습니다.
			c.readErr = fmt.Errorf("cdp: 메시지 파싱: %w", err)
			return
		}

		// id가 있으면 응답, 없으면 이벤트입니다.
		if msg.ID != 0 {
			c.mu.Lock()
			ch, ok := c.pending[msg.ID]
			c.mu.Unlock()
			if ok {
				ch <- &msg
			}
			continue
		}

		c.dispatch(Event{Method: msg.Method, SessionID: msg.SessionID, Params: msg.Params})
	}
}

// dispatch는 이벤트를 관심 있는 구독자들에게 전달합니다.
// 버퍼가 찬 구독자는 건너뜁니다 — 느린 소비자 하나가 읽기 루프를 막으면 안 됩니다.
//
// 전송을 락 안에서 하는 것이 중요합니다. 락을 놓고 보내면 그 사이 구독이
// 취소되어 채널이 닫힐 수 있고, 닫힌 채널에 전송하면 패닉입니다. 전송이
// 논블로킹이라 락을 쥔 채로 해도 읽기 루프가 막히지 않습니다.
func (c *Conn) dispatch(ev Event) {
	c.mu.Lock()
	defer c.mu.Unlock()

	for sub := range c.subs {
		if !sub.wants(ev.Method) {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
		}
	}
}

// finish는 대기 중인 호출을 모두 깨우고 연결을 닫힌 상태로 표시합니다.
//
// 구독 채널은 여기서 닫지 않습니다. 닫는 책임은 Subscribe가 돌려준 취소
// 함수에 있고, 여기서도 닫으면 이중 close로 패닉이 납니다. 대기 중인
// 구독자는 done 채널로 종료를 알 수 있습니다.
func (c *Conn) finish() {
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		c.mu.Unlock()
		close(c.done)
	})
}

// Done은 연결이 닫히면 닫히는 채널입니다.
func (c *Conn) Done() <-chan struct{} { return c.done }

// Close는 연결을 닫습니다.
func (c *Conn) Close() error {
	err := c.ws.Close(websocket.StatusNormalClosure, "")
	c.finish()
	return err
}
