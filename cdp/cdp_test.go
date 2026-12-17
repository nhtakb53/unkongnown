package cdp

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeBrowser는 CDP를 흉내 내는 WebSocket 서버입니다.
// 실제 Chrome 없이 클라이언트의 프로토콜 처리를 검증하기 위한 것입니다.
type fakeBrowser struct {
	url string

	mu     sync.Mutex
	calls  []string
	events chan message
}

func newFakeBrowser(t *testing.T) *fakeBrowser {
	t.Helper()

	fb := &fakeBrowser{events: make(chan message, 32)}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()

		// 이벤트 송신기.
		go func() {
			for {
				select {
				case ev := <-fb.events:
					b, _ := json.Marshal(ev)
					if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
						return
					}
				case <-ctx.Done():
					return
				}
			}
		}()

		for {
			_, data, err := ws.Read(ctx)
			if err != nil {
				return
			}
			var req message
			if err := json.Unmarshal(data, &req); err != nil {
				return
			}

			fb.mu.Lock()
			fb.calls = append(fb.calls, req.Method)
			fb.mu.Unlock()

			resp := message{ID: req.ID}
			switch req.Method {
			case "Test.fail":
				resp.Error = &Error{Code: -32000, Message: "의도된 실패"}
			case "Test.echo":
				resp.Result = req.Params
			default:
				resp.Result = json.RawMessage(`{"ok":true}`)
			}
			b, _ := json.Marshal(resp)
			if err := ws.Write(ctx, websocket.MessageText, b); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	fb.url = "ws" + strings.TrimPrefix(srv.URL, "http")
	return fb
}

func (fb *fakeBrowser) send(method string) {
	fb.events <- message{Method: method, Params: json.RawMessage(`{"n":1}`)}
}

func (fb *fakeBrowser) called() []string {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	out := make([]string, len(fb.calls))
	copy(out, fb.calls)
	return out
}

func dial(t *testing.T, url string) *Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	t.Cleanup(cancel)

	conn, err := Dial(ctx, url)
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func TestCallRoundTrip(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)
	ctx := context.Background()

	var out struct {
		Value string `json:"value"`
	}
	if err := conn.Call(ctx, "", "Test.echo", map[string]any{"value": "안녕"}, &out); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if out.Value != "안녕" {
		t.Errorf("value = %q", out.Value)
	}
}

func TestCallPropagatesProtocolError(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	err := conn.Call(context.Background(), "", "Test.fail", nil, nil)
	if err == nil {
		t.Fatal("오류가 전달되지 않음")
	}
	var protoErr *Error
	if !errors.As(err, &protoErr) {
		t.Fatalf("*cdp.Error가 아님: %T", err)
	}
	if protoErr.Code != -32000 {
		t.Errorf("code = %d", protoErr.Code)
	}
}

// TestForbidBlocksBeforeSending은 금지된 메서드가 아예 전송되지 않는지
// 확인합니다. 오류만 돌려주고 실제로는 보냈다면 의미가 없습니다.
func TestForbidBlocksBeforeSending(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)
	ctx := context.Background()

	conn.Forbid("3층에서 탐지됨", "Runtime.enable")

	err := conn.Call(ctx, "", "Runtime.enable", nil, nil)
	if !errors.Is(err, ErrForbidden) {
		t.Fatalf("err = %v, want ErrForbidden", err)
	}
	if !strings.Contains(err.Error(), "3층에서 탐지됨") {
		t.Errorf("사유가 오류에 실리지 않음: %v", err)
	}

	// 허용된 메서드는 통과해야 합니다.
	if err := conn.Call(ctx, "", "Page.enable", nil, nil); err != nil {
		t.Fatalf("Page.enable: %v", err)
	}

	for _, m := range fb.called() {
		if m == "Runtime.enable" {
			t.Error("금지된 메서드가 실제로 전송됨")
		}
	}
}

func TestSubscribeFiltersByMethod(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	events, cancel := conn.Subscribe("Page.loadEventFired")
	defer cancel()

	fb.send("Network.requestWillBeSent") // 관심 없음
	fb.send("Page.loadEventFired")       // 관심 있음

	select {
	case ev := <-events:
		if ev.Method != "Page.loadEventFired" {
			t.Errorf("관심 없는 이벤트를 받음: %s", ev.Method)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("이벤트가 도착하지 않음")
	}
}

func TestSubscribeAllReceivesEverything(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	events, cancel := conn.Subscribe()
	defer cancel()

	fb.send("A.one")
	select {
	case ev := <-events:
		if ev.Method != "A.one" {
			t.Errorf("method = %s", ev.Method)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("전체 구독인데 이벤트가 안 옴")
	}
}

// TestSubscribeCancelIsRaceFree는 이벤트가 쏟아지는 동안 구독을 취소해도
// 닫힌 채널 전송으로 패닉하지 않는지 확인합니다.
//
// 전송을 락 밖에서 하면 dispatch가 대상 목록을 만든 뒤 취소가 채널을 닫아
// 패닉이 납니다. 창이 좁아 평범한 테스트로는 잡히지 않습니다.
func TestSubscribeCancelIsRaceFree(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	var wg sync.WaitGroup
	stop := make(chan struct{})

	// 이벤트를 계속 흘려보냅니다.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stop:
				return
			default:
				fb.send("Spam.event")
			}
		}
	}()

	// 그 와중에 구독을 붙였다 뗐다 반복합니다.
	for range 300 {
		_, cancel := conn.Subscribe("Spam.event")
		cancel()
	}

	close(stop)
	wg.Wait()
}

func TestCallAfterCloseFailsFast(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	if err := conn.Call(context.Background(), "", "Test.echo", nil, nil); err != nil {
		t.Fatalf("Call: %v", err)
	}
	_ = conn.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	err := conn.Call(ctx, "", "Test.echo", nil, nil)
	if err == nil {
		t.Fatal("닫힌 연결에서 호출이 성공함")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Error("매달렸다가 타임아웃됨 — 즉시 실패해야 함")
	}
}

func TestCallRespectsContext(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := conn.Call(ctx, "", "Test.echo", nil, nil); err == nil {
		t.Error("취소된 컨텍스트인데 오류가 없음")
	}
}

// TestConcurrentCalls는 여러 goroutine이 동시에 호출해도 응답이 뒤섞이지
// 않는지 확인합니다. id로 짝짓기가 제대로 되어야 합니다.
func TestConcurrentCalls(t *testing.T) {
	fb := newFakeBrowser(t)
	conn := dial(t, fb.url)
	ctx := context.Background()

	var wg sync.WaitGroup
	for i := range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			want := strings.Repeat("x", i+1)
			var out struct {
				Value string `json:"value"`
			}
			if err := conn.Call(ctx, "", "Test.echo",
				map[string]any{"value": want}, &out); err != nil {
				t.Errorf("Call: %v", err)
				return
			}
			if out.Value != want {
				t.Errorf("응답이 뒤섞임: got %q, want %q", out.Value, want)
			}
		}()
	}
	wg.Wait()
}
