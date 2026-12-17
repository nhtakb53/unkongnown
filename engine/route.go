package engine

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"

	"github.com/nhtakb53/unkongnown/cdp"
)

// 네트워크 가로채기.
//
// 요청을 멈춰 세우고 통과·차단·위조를 고를 수 있습니다. 응답을 지어내
// 백엔드 없이 테스트하거나, 광고·추적기를 잘라 테스트를 빠르게 하거나,
// 어떤 요청이 나갔는지 검증하는 데 씁니다.
//
// # 반드시 알아야 할 것
//
// Fetch.enable은 조건에 맞는 모든 요청을 멈춰 세우고 클라이언트가
// 재개시키기를 기다립니다. 처리 루프가 돌지 않으면 페이지 이동조차
// 반환되지 않습니다 — 실측에서 90초 만에 타임아웃했습니다.
//
// 그래서 매칭되는 라우트가 없는 요청도 반드시 통과시켜야 합니다.
// 하나라도 놓치면 그 요청이 영원히 멈춰 있습니다.

// Request는 멈춰 세운 요청의 내용입니다.
type Request struct {
	URL      string            `json:"url"`
	Method   string            `json:"method"`
	Headers  map[string]string `json:"headers"`
	PostData string            `json:"postData"`
}

// Route는 멈춰 세운 요청 하나에 대한 결정 권한입니다.
//
// 핸들러는 Continue·Abort·Fulfill 중 정확히 하나를 불러야 합니다.
// 아무것도 부르지 않으면 그 요청은 멈춘 채로 남습니다.
type Route struct {
	Request Request

	s         *Session
	ctx       context.Context
	requestID string

	once sync.Once
	err  error
}

// Continue는 요청을 그대로 통과시킵니다.
func (r *Route) Continue() error {
	return r.finish(func() error {
		return r.s.conn.Call(r.ctx, r.s.sessionID, "Fetch.continueRequest",
			map[string]any{"requestId": r.requestID}, nil)
	})
}

// ContinueWith는 일부를 바꿔서 통과시킵니다.
// 빈 값은 원래 것을 그대로 씁니다.
func (r *Route) ContinueWith(url, method string, headers map[string]string, body []byte) error {
	return r.finish(func() error {
		params := map[string]any{"requestId": r.requestID}
		if url != "" {
			params["url"] = url
		}
		if method != "" {
			params["method"] = method
		}
		if headers != nil {
			params["headers"] = headerList(headers)
		}
		if body != nil {
			params["postData"] = base64.StdEncoding.EncodeToString(body)
		}
		return r.s.conn.Call(r.ctx, r.s.sessionID, "Fetch.continueRequest", params, nil)
	})
}

// Abort는 요청을 실패시킵니다.
//
// reason이 비어 있으면 BlockedByClient를 씁니다. 페이지 입장에서는
// 네트워크 오류로 보입니다.
func (r *Route) Abort(reason string) error {
	if reason == "" {
		reason = "BlockedByClient"
	}
	return r.finish(func() error {
		return r.s.conn.Call(r.ctx, r.s.sessionID, "Fetch.failRequest",
			map[string]any{"requestId": r.requestID, "errorReason": reason}, nil)
	})
}

// Fulfill은 요청을 실제로 보내지 않고 응답을 지어냅니다.
func (r *Route) Fulfill(status int, contentType string, body []byte) error {
	return r.finish(func() error {
		headers := map[string]string{}
		if contentType != "" {
			headers["Content-Type"] = contentType
		}
		return r.s.conn.Call(r.ctx, r.s.sessionID, "Fetch.fulfillRequest", map[string]any{
			"requestId":       r.requestID,
			"responseCode":    status,
			"responseHeaders": headerList(headers),
			"body":            base64.StdEncoding.EncodeToString(body),
		}, nil)
	})
}

// finish는 결정을 한 번만 적용합니다.
// 핸들러가 실수로 두 번 부르면 두 번째는 조용히 무시됩니다.
func (r *Route) finish(fn func() error) error {
	r.once.Do(func() { r.err = fn() })
	return r.err
}

func headerList(h map[string]string) []map[string]string {
	out := make([]map[string]string, 0, len(h))
	for k, v := range h {
		out = append(out, map[string]string{"name": k, "value": v})
	}
	return out
}

// RouteHandler는 멈춰 세운 요청을 처리합니다.
type RouteHandler func(*Route) error

type routeRule struct {
	pattern string
	handler RouteHandler
}

// Route는 패턴에 맞는 요청을 핸들러로 넘깁니다.
//
// 패턴은 * 와일드카드를 씁니다. 여러 라우트를 걸면 먼저 등록한 것이
// 우선합니다. 어디에도 맞지 않는 요청은 그대로 통과합니다.
//
//	s.Route(ctx, "*/ads/*", func(r *Route) error { return r.Abort("") })
//	s.Route(ctx, "*/api/me", func(r *Route) error {
//	    return r.Fulfill(200, "application/json", []byte(`{"id":1}`))
//	})
func (s *Session) Route(ctx context.Context, pattern string, handler RouteHandler) error {
	if handler == nil {
		return errors.New("engine: 핸들러가 nil입니다")
	}

	s.routeMu.Lock()
	s.routes = append(s.routes, routeRule{pattern: pattern, handler: handler})
	first := len(s.routes) == 1
	s.routeMu.Unlock()

	if !first {
		return nil
	}
	return s.startRouting(ctx)
}

// Unroute는 가로채기를 멈추고 등록된 라우트를 모두 지웁니다.
func (s *Session) Unroute(ctx context.Context) error {
	s.routeMu.Lock()
	s.routes = nil
	stop := s.routeStop
	s.routeStop = nil
	s.routeMu.Unlock()

	if stop != nil {
		stop()
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()
	if err := s.conn.Call(ctx, s.sessionID, "Fetch.disable", nil, nil); err != nil {
		return fmt.Errorf("engine: Fetch.disable: %w", err)
	}
	return nil
}

// startRouting은 가로채기를 켜고 처리 루프를 띄웁니다.
func (s *Session) startRouting(ctx context.Context) error {
	events, unsubscribe := s.conn.Subscribe("Fetch.requestPaused")

	// 구독을 먼저 걸고 켭니다. 반대로 하면 켜자마자 멈춰 선 요청의
	// 알림을 놓치고, 그 요청이 영원히 대기합니다.
	enableCtx, cancel := s.withTimeout(ctx)
	defer cancel()
	if err := s.conn.Call(enableCtx, s.sessionID, "Fetch.enable", nil, nil); err != nil {
		unsubscribe()
		return fmt.Errorf("engine: Fetch.enable: %w", err)
	}

	done := make(chan struct{})
	s.routeMu.Lock()
	s.routeStop = func() {
		close(done)
		unsubscribe()
	}
	s.routeMu.Unlock()

	go s.routeLoop(events, done)
	return nil
}

// routeLoop은 멈춰 선 요청을 하나씩 처리합니다.
//
// 어떤 경우에도 요청을 그냥 두지 않는 것이 이 루프의 계약입니다.
// 하나라도 놓치면 페이지가 그 자리에서 멈춥니다.
func (s *Session) routeLoop(events <-chan cdp.Event, done <-chan struct{}) {
	for {
		select {
		case ev, ok := <-events:
			if !ok {
				return
			}
			s.handlePaused(ev)
		case <-done:
			return
		case <-s.conn.Done():
			return
		}
	}
}

func (s *Session) handlePaused(ev cdp.Event) {
	// 이 세션의 요청만 처리합니다. 같은 연결에 여러 탭이 다중화되어
	// 있으므로 남의 요청을 건드리면 안 됩니다.
	if ev.SessionID != s.sessionID {
		return
	}

	var paused struct {
		RequestID string  `json:"requestId"`
		Request   Request `json:"request"`
	}
	if err := json.Unmarshal(ev.Params, &paused); err != nil {
		return
	}

	// 처리는 백그라운드로 넘깁니다. 핸들러가 오래 걸려도 다음 요청이
	// 밀리지 않게 하기 위해서입니다.
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), s.opts.timeout())
		defer cancel()

		r := &Route{
			Request:   paused.Request,
			s:         s,
			ctx:       ctx,
			requestID: paused.RequestID,
		}

		handler := s.matchRoute(paused.Request.URL)
		if handler == nil {
			_ = r.Continue()
			return
		}
		if err := handler(r); err != nil {
			// 핸들러가 실패해도 요청을 멈춘 채 두면 페이지가 굳습니다.
			_ = r.Continue()
			return
		}
		// 핸들러가 아무 결정도 안 했으면 통과시킵니다.
		_ = r.Continue()
	}()
}

func (s *Session) matchRoute(url string) RouteHandler {
	s.routeMu.Lock()
	defer s.routeMu.Unlock()

	for _, rule := range s.routes {
		if matchPattern(rule.pattern, url) {
			return rule.handler
		}
	}
	return nil
}

// matchPattern은 * 를 임의 문자열로 보는 간단한 대조입니다.
//
// URL에는 경로 구분자가 많아 path.Match처럼 / 를 특별 취급하면 오히려
// 쓰기 불편합니다. * 하나로 무엇이든 건너뛰게 합니다.
func matchPattern(pattern, s string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}
	parts := strings.Split(pattern, "*")

	// 앞에 * 가 없으면 첫 조각으로 시작해야 합니다.
	if parts[0] != "" {
		if !strings.HasPrefix(s, parts[0]) {
			return false
		}
		s = s[len(parts[0]):]
	}
	last := len(parts) - 1

	for i := 1; i <= last; i++ {
		p := parts[i]
		if p == "" {
			continue
		}
		// 마지막 조각이고 뒤에 * 가 없으면 그것으로 끝나야 합니다.
		if i == last {
			return strings.HasSuffix(s, p)
		}
		idx := strings.Index(s, p)
		if idx < 0 {
			return false
		}
		s = s[idx+len(p):]
	}
	return true
}
