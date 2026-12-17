package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// 네트워크가 조용해질 때까지 기다리기.
//
// # 왜 필요한가
//
// 요즘 페이지는 로드 이벤트 뒤에도 계속 요청합니다. 목록을 XHR로 채우고,
// 이미지를 뒤늦게 넣고, 폰트를 나중에 부릅니다. WaitFor로 특정 요소를
// 기다릴 수 있으면 그쪽이 낫지만, "다 끝났는지"를 알아야 하는 경우가
// 있습니다 — 화면을 찍거나 전체 DOM을 훑을 때입니다.
//
// # 왜 고정 시간이 아닌가
//
// time.Sleep은 느린 날에는 모자라고 빠른 날에는 낭비입니다. 그리고
// 얼마를 자야 하는지는 아무도 모릅니다. 조용해진 것을 보고 판단하면
// 그 값을 정할 필요가 없습니다.

// inflightTracker는 세션이 사는 동안 진행 중인 요청 수를 셉니다.
//
// # 왜 세션 차원인가
//
// 처음에는 WaitForNetworkIdle이 불릴 때 구독을 시작했습니다. 그랬더니
// *이미 떠 있던* 요청을 못 봤습니다. Navigate 다음에 부르는 것이 자연스러운
// 사용법인데, 그때 문서 로드가 띄운 요청들은 이미 시작된 뒤라 조용하다고
// 답했습니다. 응답이 오기도 전에 화면을 찍게 됩니다.
//
// 그래서 붙는 시점부터 셉니다. Network 도메인은 3층 프로브에 걸리지
// 않는 것이 실측으로 확인돼 있습니다.
type inflightTracker struct {
	mu sync.Mutex
	// 요청 번호로 셉니다. 단순 카운터로는 안 됩니다 — 리다이렉트는
	// 같은 번호로 requestWillBeSent가 다시 오는데 완료는 한 번만
	// 옵니다. 실제로 로그인 흐름(303)에서 수가 영영 안 줄었습니다.
	open    map[string]struct{}
	changed chan struct{} // 버퍼 1. 수가 바뀌었다는 신호.

	unsub func()
	done  chan struct{}
}

func (t *inflightTracker) signal() {
	select {
	case t.changed <- struct{}{}:
	default:
	}
}

func (t *inflightTracker) count() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.open)
}

// startInflightTracker는 붙는 시점부터 요청 수를 세기 시작합니다.
func (s *Session) startInflightTracker(ctx context.Context) error {
	events, unsub := s.conn.Subscribe(
		"Network.requestWillBeSent",
		"Network.loadingFinished",
		"Network.loadingFailed",
	)
	if err := s.conn.Call(ctx, s.sessionID, "Network.enable", nil, nil); err != nil {
		unsub()
		return fmt.Errorf("engine: Network.enable: %w", err)
	}

	t := &inflightTracker{
		open:    map[string]struct{}{},
		changed: make(chan struct{}, 1),
		unsub:   unsub,
		done:    make(chan struct{}),
	}
	s.inflight = t

	go func() {
		defer close(t.done)
		for ev := range events {
			var p struct {
				RequestID string `json:"requestId"`
			}
			if json.Unmarshal(ev.Params, &p) != nil || p.RequestID == "" {
				continue
			}
			t.mu.Lock()
			if ev.Method == "Network.requestWillBeSent" {
				t.open[p.RequestID] = struct{}{}
			} else {
				delete(t.open, p.RequestID)
			}
			t.mu.Unlock()
			t.signal()
		}
	}()
	return nil
}

// stopInflightTracker는 추적을 멈춥니다. 두 번 불러도 됩니다.
func (s *Session) stopInflightTracker() {
	t := s.inflight
	if t == nil {
		return
	}
	s.inflight = nil
	t.unsub()
	<-t.done
}

// WaitForNetworkIdle은 새 요청이 idle 동안 없을 때까지 기다립니다.
//
// idle이 0이면 500ms를 씁니다.
//
//	s.Navigate(ctx, url)
//	s.WaitForNetworkIdle(ctx, 0)
//	png, _ := s.Screenshot(ctx)
//
// 끝없이 요청하는 페이지(폴링·광고)에서는 세션 시간 제한에 걸려 오류가
// 납니다. 조용해질 리 없는 곳에 무한정 매달리지 않기 위해서입니다.
//
// # 무엇을 기다리고 무엇을 못 기다리는가
//
// idle보다 짧은 간격으로 이어지는 요청은 끝까지 따라갑니다. idle보다
// *긴* 침묵 뒤에 시작되는 요청은 못 기다립니다 — 그 시점에는 끝난 것과
// 구분할 방법이 없기 때문입니다.
//
// 그래서 idle은 "이만큼 조용하면 끝난 것으로 본다"는 선언입니다. 페이지가
// 1초쯤 뜸을 들였다 요청한다면 idle도 그보다 커야 합니다.
func (s *Session) WaitForNetworkIdle(ctx context.Context, idle time.Duration) error {
	if idle <= 0 {
		idle = 500 * time.Millisecond
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	t := s.inflight
	if t == nil {
		return errors.New("engine: 네트워크 추적이 꺼져 있습니다")
	}

	timer := time.NewTimer(idle)
	defer timer.Stop()

	for {
		select {
		case <-t.changed:
			// 무언가 오갔습니다. 조용한 시간을 다시 셉니다.
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			timer.Reset(idle)

		case <-timer.C:
			if t.count() == 0 {
				return nil
			}
			// 아직 떠 있는 요청이 있습니다. 이벤트가 멈춘 것과 요청이
			// 끝난 것은 다릅니다.
			timer.Reset(idle)

		case <-s.conn.Done():
			return errors.New("engine: 네트워크 대기 중 연결이 끊김")

		case <-ctx.Done():
			return fmt.Errorf("engine: 네트워크가 조용해지지 않음 (진행 중 %d건): %w",
				t.count(), ctx.Err())
		}
	}
}
