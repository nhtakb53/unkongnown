package probe

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"time"

	"github.com/nhtakb53/unkongnown/internal/jsprobe"
)

// maxPending은 동시에 보관할 미완 캡처 수의 상한입니다.
// 페이지를 열고 JS 결과를 안 보내는 클라이언트가 쌓여도 메모리가 새지 않게 합니다.
const maxPending = 64

// Collector는 페이지 로드와 JS 결과 전송을 짝지어 완전한 캡처를 조립합니다.
//
//	GET  /         네트워크 지문(0·1층)을 보관하고 토큰이 박힌 계측 페이지를 반환
//	POST /collect  토큰으로 보관분을 찾아 JS 결과(2~4층)를 붙여 완성
//
// GET의 지문을 쓰는 이유는 POST에는 Content-Type 같은 헤더가 더 붙어
// 헤더 순서가 달라지기 때문입니다. 기준선으로는 평범한 내비게이션 요청인
// GET 쪽이 맞습니다.
type Collector struct {
	// Label은 완성된 캡처에 붙일 이름입니다.
	Label string

	// RequireJS가 참이면 JS 결과가 도착해야 캡처가 완성됩니다.
	// 거짓이면 페이지 로드만으로 완성 처리합니다 — JS를 실행하지 않는
	// HTTP 클라이언트로 기준선을 뜰 때 씁니다.
	RequireJS bool

	// WebRTC가 참이면 ICE 후보 수집까지 합니다.
	// 외부 STUN 서버를 부르므로 기본값이 아닙니다.
	WebRTC bool

	// Behavior가 참이면 정적 지문 페이지 대신 행동 계측 페이지를 서빙합니다.
	//
	// 두 페이지는 목적이 다릅니다. 정적 페이지는 로드만으로 값이 나오지만,
	// 행동 페이지는 사람이든 엔진이든 실제로 조작해야 값이 생깁니다.
	// 재는 것이 "무엇을 보고하는가"가 아니라 "어떻게 움직이는가"라서입니다.
	Behavior bool

	mu      sync.Mutex
	pending map[string]*Capture
	order   []string // 삽입 순서. 상한 초과 시 오래된 것부터 버립니다.

	once sync.Once
	done chan *Capture
}

func (c *Collector) init() {
	c.once.Do(func() {
		c.pending = make(map[string]*Capture)
		c.done = make(chan *Capture, 8)
	})
}

// Handler는 계측 페이지와 수집 엔드포인트를 제공합니다.
func (c *Collector) Handler() http.Handler {
	c.init()

	mux := http.NewServeMux()
	mux.HandleFunc("GET /", c.handleIndex)
	mux.HandleFunc("POST /collect", c.handleCollect)
	return mux
}

// Wait는 완성된 캡처 하나를 기다립니다.
func (c *Collector) Wait(ctx context.Context) (*Capture, error) {
	c.init()

	select {
	case cap := <-c.done:
		return cap, nil
	case <-ctx.Done():
		return nil, c.timeoutError(ctx.Err())
	}
}

// timeoutError는 왜 못 받았는지 구분해 알려줍니다.
// 페이지는 열렸는데 JS 결과가 안 온 경우와 아무도 안 온 경우는 원인이 다릅니다.
func (c *Collector) timeoutError(cause error) error {
	c.mu.Lock()
	n := len(c.pending)
	c.mu.Unlock()

	if n > 0 {
		return fmt.Errorf("페이지는 %d번 열렸으나 JS 결과가 도착하지 않았습니다 "+
			"(브라우저 탭에서 오류를 확인하세요): %w", n, cause)
	}
	return fmt.Errorf("접속이 없었습니다: %w", cause)
}

func (c *Collector) handleIndex(w http.ResponseWriter, r *http.Request) {
	capture, err := NewCapture(r, c.Label)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	// JS를 기다리지 않는 모드에서는 여기서 바로 완성입니다.
	if !c.RequireJS {
		c.emit(capture)
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		_, _ = w.Write([]byte("captured\n"))
		return
	}

	token, err := jsprobe.NewToken()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	makePage := func(tok string) (string, error) {
		return jsprobe.PageWith(tok, jsprobe.Options{WebRTC: c.WebRTC})
	}
	if c.Behavior {
		makePage = jsprobe.BehaviorPage
	}
	page, err := makePage(token)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	c.store(token, capture)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 계측 페이지는 캐시되면 안 됩니다. 토큰이 매번 달라야 하기 때문입니다.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(page))
}

func (c *Collector) handleCollect(w http.ResponseWriter, r *http.Request) {
	var sub jsprobe.Submission
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4<<20))
	if err := dec.Decode(&sub); err != nil {
		http.Error(w, "본문 파싱 실패: "+err.Error(), http.StatusBadRequest)
		return
	}

	capture, ok := c.take(sub.Token)
	if !ok {
		http.Error(w, "알 수 없거나 만료된 토큰", http.StatusNotFound)
		return
	}

	capture.JS = &sub.Result
	c.emit(capture)

	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write([]byte(`{"ok":true}` + "\n"))
}

func (c *Collector) store(token string, capture *Capture) {
	c.mu.Lock()
	defer c.mu.Unlock()

	// 상한을 넘으면 가장 오래된 것부터 버립니다.
	for len(c.order) >= maxPending {
		delete(c.pending, c.order[0])
		c.order = c.order[1:]
	}
	c.pending[token] = capture
	c.order = append(c.order, token)
}

func (c *Collector) take(token string) (*Capture, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()

	capture, ok := c.pending[token]
	if !ok {
		return nil, false
	}
	delete(c.pending, token)
	for i, t := range c.order {
		if t == token {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	return capture, true
}

// emit은 완성된 캡처를 내보냅니다. 아무도 기다리지 않으면 버립니다 —
// probe 모드처럼 계속 도는 경우에 채널이 막히지 않게 하기 위해서입니다.
func (c *Collector) emit(capture *Capture) {
	select {
	case c.done <- capture:
	default:
	}
}

// ErrNoCapture는 캡처를 얻지 못했을 때의 기본 오류입니다.
var ErrNoCapture = errors.New("probe: 캡처를 받지 못함")

// WaitTimeout은 Wait에 시간 제한을 붙인 편의 함수입니다.
func (c *Collector) WaitTimeout(d time.Duration) (*Capture, error) {
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	return c.Wait(ctx)
}
