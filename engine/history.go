package engine

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// 방문 기록 이동.
//
// # 왜 Eval로 하지 않는가
//
// history.back()을 평가하면 되는 것처럼 보이지만 두 가지가 어긋납니다.
//
// 첫째, 그 호출은 즉시 돌아옵니다. 이동이 끝났는지 알 수 없어서 다음
// 조작이 옛 문서를 붙잡습니다.
//
// 둘째, 격리 세계에서 부르는 것은 사용자 제스처가 아닙니다. 페이지가
// beforeunload를 걸어 두었으면 브라우저가 다르게 처리할 수 있습니다.
//
// CDP의 Page.navigateToHistoryEntry는 브라우저에게 직접 시킵니다.
// 그리고 우리는 로드가 끝날 때까지 기다립니다.

// historyEntry는 방문 기록 항목 하나입니다.
type historyEntry struct {
	ID    int    `json:"id"`
	URL   string `json:"url"`
	Title string `json:"title"`
}

// history는 현재 탭의 방문 기록입니다.
type history struct {
	CurrentIndex int            `json:"currentIndex"`
	Entries      []historyEntry `json:"entries"`
}

// ErrNoHistory는 더 갈 곳이 없을 때입니다.
//
//	if errors.Is(err, engine.ErrNoHistory) { ... }
var ErrNoHistory = errors.New("engine: 그 방향으로 갈 기록이 없습니다")

// Back은 방문 기록에서 뒤로 갑니다.
//
// 로드가 끝날 때까지 기다립니다. 더 뒤가 없으면 ErrNoHistory입니다 —
// 조용히 아무것도 안 하면 다음 검증이 엉뚱한 페이지를 보게 됩니다.
func (s *Session) Back(ctx context.Context) error { return s.goHistory(ctx, -1, "뒤로") }

// Forward는 방문 기록에서 앞으로 갑니다.
func (s *Session) Forward(ctx context.Context) error { return s.goHistory(ctx, +1, "앞으로") }

func (s *Session) goHistory(ctx context.Context, delta int, what string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var h history
	if err := s.conn.Call(ctx, s.sessionID, "Page.getNavigationHistory", nil, &h); err != nil {
		return fmt.Errorf("engine: 방문 기록 읽기: %w", err)
	}

	want := h.CurrentIndex + delta
	if want < 0 || want >= len(h.Entries) {
		return fmt.Errorf("engine: %s 갈 수 없습니다 (기록 %d개 중 %d번째): %w",
			what, len(h.Entries), h.CurrentIndex, ErrNoHistory)
	}

	target := h.Entries[want]
	err := s.conn.Call(ctx, s.sessionID, "Page.navigateToHistoryEntry",
		map[string]any{"entryId": target.ID}, nil)
	if err != nil {
		return fmt.Errorf("engine: %s 이동: %w", what, err)
	}

	// 문서가 바뀌었으므로 격리 세계는 사라졌습니다.
	s.invalidateWorld()

	return s.waitHistoryLanded(ctx, target.URL, what)
}

// waitHistoryLanded는 목표 주소에 도착하고 문서가 준비될 때까지 기다립니다.
//
// # 왜 로드 이벤트를 안 쓰는가
//
// 뒤로 갈 때 Chrome은 문서를 되살릴 수 있습니다(bfcache). 그러면 load가
// 아예 안 뜹니다. 실제로 처음에는 loadEventFired를 기다리다 매번 시간
// 초과가 났습니다.
//
// 대신 주소와 준비 상태를 봅니다. 다시 그렸든 되살렸든 둘 다 맞습니다.
//
// # 얼마나 자주 실제로 기다리는가
//
// 거의 안 기다립니다. 뒤로 가기는 기록 캐시로 즉시 도착하는 경우가
// 대부분이고, no-store를 붙여도 그렇습니다. 로컬에서는 기다리는 상황을
// 만들지 못해 이 대기가 실패하는 시험을 쓸 수 없었습니다.
//
// 그래도 둡니다. 느린 망이나 교차 출처처럼 즉시 도착하지 않는 경우가
// 있고, 그때 조용히 성공을 돌려주면 호출자가 엉뚱한 페이지에서 다음
// 줄을 실행합니다. 값이 싼 방어입니다.
func (s *Session) waitHistoryLanded(ctx context.Context, want, what string) error {
	for {
		var state struct {
			URL   string `json:"url"`
			Ready string `json:"ready"`
		}
		err := s.Eval(ctx, `({url: location.href, ready: document.readyState})`, &state)
		if err == nil && state.URL == want && state.Ready != "loading" {
			return nil
		}

		select {
		case <-s.conn.Done():
			return fmt.Errorf("engine: %s 이동 중 연결이 끊김", what)
		case <-ctx.Done():
			return fmt.Errorf("engine: %s 이동 후 %s에 도착하지 못함: %w",
				what, want, ctx.Err())
		case <-time.After(s.opts.pollInterval()):
		}
	}
}

// Reload는 현재 페이지를 다시 불러옵니다.
//
// 캐시를 씁니다. 캐시를 무시하려면 ReloadHard를 쓰십시오.
func (s *Session) Reload(ctx context.Context) error { return s.reload(ctx, false) }

// ReloadHard는 캐시를 무시하고 다시 불러옵니다.
//
// 사람으로 치면 Shift를 누른 새로고침입니다. 캐시 때문에 안 보이는
// 변경을 확인할 때 씁니다.
func (s *Session) ReloadHard(ctx context.Context) error { return s.reload(ctx, true) }

func (s *Session) reload(ctx context.Context, ignoreCache bool) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	events, unsubscribe := s.conn.Subscribe("Page.loadEventFired")
	defer unsubscribe()

	err := s.conn.Call(ctx, s.sessionID, "Page.reload",
		map[string]any{"ignoreCache": ignoreCache}, nil)
	if err != nil {
		return fmt.Errorf("engine: 새로고침: %w", err)
	}

	s.invalidateWorld()

	select {
	case <-events:
		return nil
	case <-s.conn.Done():
		return errors.New("engine: 새로고침 중 연결이 끊김")
	case <-ctx.Done():
		return fmt.Errorf("engine: 새로고침 대기: %w", ctx.Err())
	}
}

// CanGoBack은 뒤로 갈 곳이 있는지 봅니다.
//
// Back을 부르기 전에 확인하고 싶을 때 씁니다.
func (s *Session) CanGoBack(ctx context.Context) (bool, error) {
	h, err := s.navigationHistory(ctx)
	if err != nil {
		return false, err
	}
	return h.CurrentIndex > 0, nil
}

// CanGoForward는 앞으로 갈 곳이 있는지 봅니다.
func (s *Session) CanGoForward(ctx context.Context) (bool, error) {
	h, err := s.navigationHistory(ctx)
	if err != nil {
		return false, err
	}
	return h.CurrentIndex < len(h.Entries)-1, nil
}

func (s *Session) navigationHistory(ctx context.Context) (history, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var h history
	if err := s.conn.Call(ctx, s.sessionID, "Page.getNavigationHistory", nil, &h); err != nil {
		return h, fmt.Errorf("engine: 방문 기록 읽기: %w", err)
	}
	return h, nil
}
