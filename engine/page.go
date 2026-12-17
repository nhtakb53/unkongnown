package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// 새 탭과 팝업을 다룹니다.
//
// SSO 로그인이나 결제처럼 새 창이 열리는 흐름은 흔한데, 창이 열리는 순간
// 원래 세션은 손쓸 방법이 없습니다. 새 탭에 붙어 조종할 수단이 필요합니다.
//
// Target.setAutoAttach가 3층 프로브에 걸리지 않는 것은 실측으로 확인했습니다.

// enableTargetDiscovery는 새 타깃 생성 알림을 한 번만 켭니다.
//
// 페이지 세션에 Target.setAutoAttach를 거는 방법도 있지만, 그쪽은 그
// 페이지의 하위 타깃(워커·전용 프레임)만 잡습니다. 새로 열리는 탭은
// 브라우저 수준 사건이라 브라우저 세션에서 지켜봐야 합니다.
//
// 필요해지기 전에는 켜지 않는다는 원칙을 여기서도 지킵니다.
func (s *Session) enableTargetDiscovery(ctx context.Context) error {
	s.attachOnce.Do(func() {
		s.attachErr = s.conn.Call(ctx, "", "Target.setDiscoverTargets",
			map[string]any{"discover": true}, nil)
	})
	return s.attachErr
}

// targetCreated는 Target.targetCreated 이벤트의 내용입니다.
type targetCreated struct {
	TargetInfo struct {
		TargetID string `json:"targetId"`
		Type     string `json:"type"`
		URL      string `json:"url"`
		OpenerID string `json:"openerId"`
	} `json:"targetInfo"`
}

// ExpectPopup은 trigger가 여는 새 탭을 받아 그 탭의 세션을 돌려줍니다.
//
// 구독을 trigger *이전에* 걸어야 합니다. 창이 열리는 것은 클릭 직후이므로,
// 클릭하고 나서 구독하면 이미 지나간 이벤트를 기다리게 됩니다.
//
//	popup, err := s.ExpectPopup(ctx, func() error {
//	    return s.Click(ctx, "a[target=_blank]")
//	})
//	defer popup.Close()   // 그 탭만 닫습니다
func (s *Session) ExpectPopup(ctx context.Context, trigger func() error) (*Session, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if err := s.enableTargetDiscovery(ctx); err != nil {
		return nil, fmt.Errorf("engine: 타깃 감지 설정: %w", err)
	}

	events, unsubscribe := s.conn.Subscribe("Target.targetCreated")
	defer unsubscribe()

	if err := trigger(); err != nil {
		return nil, err
	}

	for {
		select {
		case ev := <-events:
			var tc targetCreated
			if err := json.Unmarshal(ev.Params, &tc); err != nil {
				continue
			}
			// 워커·서비스워커도 같은 이벤트로 옵니다. 페이지만 봅니다.
			if tc.TargetInfo.Type != "page" {
				continue
			}
			// 우리가 연 창인지 확인합니다. 다른 탭에서 열린 창을
			// 가로채면 안 됩니다.
			if tc.TargetInfo.OpenerID != "" && tc.TargetInfo.OpenerID != s.targetID {
				continue
			}
			if tc.TargetInfo.TargetID == s.targetID {
				continue
			}

			var attached struct {
				SessionID string `json:"sessionId"`
			}
			if err := s.conn.Call(ctx, "", "Target.attachToTarget", map[string]any{
				"targetId": tc.TargetInfo.TargetID, "flatten": true,
			}, &attached); err != nil {
				return nil, fmt.Errorf("engine: 새 탭에 붙기: %w", err)
			}
			return s.derivePage(ctx, attached.SessionID, tc.TargetInfo.TargetID)

		case <-s.conn.Done():
			return nil, errors.New("engine: 팝업 대기 중 연결이 끊김")
		case <-ctx.Done():
			return nil, fmt.Errorf("engine: 새 탭이 열리지 않음: %w", ctx.Err())
		}
	}
}

// NewPage는 빈 탭을 새로 열고 그 세션을 돌려줍니다.
func (s *Session) NewPage(ctx context.Context) (*Session, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := s.conn.Call(ctx, "", "Target.createTarget",
		map[string]any{"url": "about:blank"}, &created); err != nil {
		return nil, fmt.Errorf("engine: 탭 생성: %w", err)
	}

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.conn.Call(ctx, "", "Target.attachToTarget",
		map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		return nil, fmt.Errorf("engine: 탭에 붙기: %w", err)
	}
	return s.derivePage(ctx, attached.SessionID, created.TargetID)
}

// derivePage는 다른 탭에 묶인 세션을 만듭니다.
//
// 브라우저와 연결은 공유하되 타깃과 세션 식별자가 다르므로, 격리 세계도
// 따로 만들어야 합니다.
func (s *Session) derivePage(ctx context.Context, sessionID, targetID string) (*Session, error) {
	page := &Session{
		opts:      s.opts,
		chrome:    s.chrome,
		conn:      s.conn,
		targetID:  targetID,
		sessionID: sessionID,
		human:     s.human,
		kind:      kindPage,
	}

	// 새 탭에도 Page 이벤트가 필요합니다. 로드 완료를 기다리려면요.
	if err := page.conn.Call(ctx, sessionID, "Page.enable", nil, nil); err != nil {
		return nil, fmt.Errorf("engine: 새 탭 Page.enable: %w", err)
	}
	if err := page.applyViewport(ctx); err != nil {
		return nil, err
	}
	return page, nil
}

// PageInfo는 열려 있는 탭 하나의 정보입니다.
type PageInfo struct {
	TargetID string `json:"targetId"`
	Type     string `json:"type"`
	Title    string `json:"title"`
	URL      string `json:"url"`
}

// Pages는 열려 있는 탭 목록을 돌려줍니다.
func (s *Session) Pages(ctx context.Context) ([]PageInfo, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var res struct {
		TargetInfos []PageInfo `json:"targetInfos"`
	}
	if err := s.conn.Call(ctx, "", "Target.getTargets", nil, &res); err != nil {
		return nil, fmt.Errorf("engine: 탭 목록: %w", err)
	}

	out := make([]PageInfo, 0, len(res.TargetInfos))
	for _, t := range res.TargetInfos {
		if t.Type == "page" {
			out = append(out, t)
		}
	}
	return out, nil
}

// Activate는 이 탭을 앞으로 가져옵니다.
//
// 헤드리스에서는 보이지 않지만, 백그라운드 탭은 렌더링과 타이머가
// 제한되므로 조작 전에 활성화하는 편이 안전합니다.
func (s *Session) Activate(ctx context.Context) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if err := s.conn.Call(ctx, "", "Target.activateTarget",
		map[string]any{"targetId": s.targetID}, nil); err != nil {
		return fmt.Errorf("engine: 탭 활성화: %w", err)
	}
	return nil
}

// TargetID는 이 세션이 붙어 있는 탭의 식별자입니다.
func (s *Session) TargetID() string { return s.targetID }

// IsPage는 이 세션이 별도 탭인지 알려줍니다.
func (s *Session) IsPage() bool { return s.kind == kindPage }

// WaitForLoad는 이 탭의 문서 로드가 끝날 때까지 기다립니다.
//
// 이벤트를 기다리지 않고 상태를 되묻습니다. 팝업에 붙는 시점은 창이 열린
// 직후인데, 그 사이 로드 이벤트가 이미 지나갔을 수 있습니다. 오지 않을
// 이벤트를 기다리면 그대로 멈춥니다.
//
// about:blank는 아직 로드되지 않은 것으로 봅니다. 팝업은 빈 문서로 열린
// 뒤 실제 주소로 이동하므로, 그 상태에서 내용을 읽으면 빈 페이지를
// 보게 되기 때문입니다.
func (s *Session) WaitForLoad(ctx context.Context) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	const js = `({ ready: document.readyState, url: location.href })`
	var last string

	for {
		var st struct {
			Ready string `json:"ready"`
			URL   string `json:"url"`
		}
		err := s.Eval(ctx, js, &st)
		if err != nil && !isStaleContext(err) {
			return err
		}
		if err == nil {
			last = st.Ready + " " + st.URL
			if st.Ready == "complete" && st.URL != "about:blank" {
				s.invalidateWorld()
				return nil
			}
		}

		select {
		case <-s.conn.Done():
			return errors.New("engine: 로드 대기 중 연결이 끊김")
		case <-ctx.Done():
			return fmt.Errorf("engine: 로드가 끝나지 않음 (마지막 상태: %s): %w", last, ctx.Err())
		case <-time.After(s.opts.pollInterval()):
		}
	}
}
