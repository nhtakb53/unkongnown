package engine

import (
	"context"
	"fmt"
)

// iframe 안을 조작하려면 두 가지가 필요합니다.
//
// 첫째, 격리 세계는 프레임마다 따로 만들어야 합니다. 최상위 프레임의
// 컨텍스트 ID로는 자식 프레임의 DOM에 닿지 못합니다.
//
// 둘째, 좌표계가 다릅니다. 프레임 안에서 getBoundingClientRect()를 부르면
// 그 프레임 기준 좌표가 나오는데, Input.dispatchMouseEvent는 페이지 전체
// 좌표를 받습니다. iframe이 놓인 위치만큼 더하지 않으면 엉뚱한 곳이
// 눌립니다.
//
// 메서드를 별도 타입에 복제하는 대신, 프레임에 묶인 파생 세션을 돌려줍니다.
// 연결과 브라우저를 공유하므로 기존 API가 그대로 동작합니다.

// jsFrameOffset은 iframe을 화면 안으로 끌어온 뒤 콘텐츠 영역이 시작되는
// 좌표를 돌려줍니다.
//
// 테두리와 패딩을 더하는 이유는, 프레임 내부 좌표의 원점이 iframe 상자의
// 바깥 모서리가 아니라 콘텐츠 영역의 왼쪽 위이기 때문입니다.
//
// 먼저 스크롤하는 이유는 프레임 안의 조작 가능성 검사가 프레임 자신의
// 뷰포트만 보기 때문입니다. 프레임 안에서는 버튼이 멀쩡히 보이는데
// iframe 자체가 부모 화면 밖에 있으면, 클릭 좌표가 화면 바깥이 되어
// 아무 일도 일어나지 않습니다.
const jsFrameOffset = `(selector) => {
  const el = document.querySelector(selector);
  if (el === null) return null;
  el.scrollIntoView({ block: "center", inline: "center", behavior: "instant" });
  const r = el.getBoundingClientRect();
  const st = getComputedStyle(el);
  return {
    x: r.left + parseFloat(st.borderLeftWidth || 0) + parseFloat(st.paddingLeft || 0),
    y: r.top + parseFloat(st.borderTopWidth || 0) + parseFloat(st.paddingTop || 0),
  };
}`

// Frame은 iframe 안을 조작하는 파생 세션을 돌려줍니다.
//
// 돌려받은 세션은 원래 세션과 브라우저·연결을 공유하며, 모든 조작이 해당
// 프레임 안에서 이뤄집니다. Close를 불러도 브라우저는 닫히지 않습니다.
//
//	f, err := s.Frame(ctx, "iframe#payment")
//	f.Fill(ctx, "#card", "4242424242424242")
//
// 프레임이 다시 로드되면 좌표와 격리 세계가 낡습니다. 그때는 Frame을
// 다시 부르세요.
func (s *Session) Frame(ctx context.Context, iframeSelector string) (*Session, error) {
	if err := s.WaitFor(ctx, iframeSelector); err != nil {
		return nil, err
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	frameID, err := s.frameIDOf(ctx, iframeSelector)
	if err != nil {
		return nil, err
	}

	offset, err := s.frameOffsetOf(ctx, iframeSelector)
	if err != nil {
		return nil, err
	}

	// 값 복사로 파생합니다. 뮤텍스와 격리 세계는 새로 시작해야 하므로
	// 필드를 직접 채웁니다.
	child := &Session{
		opts:      s.opts,
		chrome:    s.chrome,
		conn:      s.conn,
		targetID:  s.targetID,
		sessionID: s.sessionID,
		human:     s.human,

		frameID:     frameID,
		frameOffset: Point{X: s.frameOffset.X + offset.X, Y: s.frameOffset.Y + offset.Y},
		kind:        kindFrame,
		parent:      s,
		frameSel:    iframeSelector,
	}
	return child, nil
}

// refreshFrameOffset은 조작 직전에 프레임 위치를 다시 잽니다.
//
// 페이지가 스크롤되거나 위쪽 내용이 바뀌면 iframe이 움직입니다. 처음
// 쟀던 오프셋을 계속 쓰면 그만큼 어긋난 곳을 누르게 됩니다.
// 재는 과정에서 iframe을 화면 안으로 끌어오기도 합니다.
func (s *Session) refreshFrameOffset(ctx context.Context) error {
	if s.kind != kindFrame || s.parent == nil {
		return nil
	}
	// 부모가 또 프레임이면 그쪽부터 맞춥니다.
	if err := s.parent.refreshFrameOffset(ctx); err != nil {
		return err
	}

	offset, err := s.parent.frameOffsetOf(ctx, s.frameSel)
	if err != nil {
		return err
	}
	parentOffset := s.parent.FrameOffset()
	s.setFrameOffset(Point{
		X: parentOffset.X + offset.X,
		Y: parentOffset.Y + offset.Y,
	})
	return nil
}

func (s *Session) setFrameOffset(p Point) {
	s.mu.Lock()
	s.frameOffset = p
	s.mu.Unlock()
}

// frameIDOf는 iframe 요소가 담고 있는 프레임의 식별자를 찾습니다.
//
// 프레임 트리를 URL로 뒤지지 않는 이유는 같은 URL을 쓰는 iframe이 둘
// 이상일 수 있기 때문입니다. DOM.describeNode는 프레임 소유 요소에 대해
// frameId를 직접 돌려줍니다.
func (s *Session) frameIDOf(ctx context.Context, selector string) (string, error) {
	nodeID, err := s.nodeID(ctx, selector)
	if err != nil {
		return "", err
	}

	var described struct {
		Node struct {
			FrameID  string `json:"frameId"`
			NodeName string `json:"nodeName"`
		} `json:"node"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "DOM.describeNode",
		map[string]any{"nodeId": nodeID}, &described); err != nil {
		return "", fmt.Errorf("engine: %s 노드 설명: %w", selector, err)
	}
	if described.Node.FrameID == "" {
		return "", fmt.Errorf("engine: %s는 프레임을 담고 있지 않습니다 (<%s>)",
			selector, described.Node.NodeName)
	}
	return described.Node.FrameID, nil
}

// frameOffsetOf는 iframe 콘텐츠 영역의 시작 좌표를 부모 기준으로 잽니다.
func (s *Session) frameOffsetOf(ctx context.Context, selector string) (Point, error) {
	var out *struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if err := s.Call(ctx, jsFrameOffset, []any{selector}, &out); err != nil {
		return Point{}, err
	}
	if out == nil {
		return Point{}, fmt.Errorf("engine: %s가 사라짐", selector)
	}
	return Point{X: out.X, Y: out.Y}, nil
}

// IsFrame은 이 세션이 프레임에 묶인 파생 세션인지 알려줍니다.
func (s *Session) IsFrame() bool { return s.kind == kindFrame }

// FrameOffset은 이 프레임이 페이지 안에서 놓인 위치입니다.
// 최상위 프레임이면 원점입니다.
func (s *Session) FrameOffset() Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.frameOffset
}
