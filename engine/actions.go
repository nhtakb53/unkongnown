package engine

import (
	"context"
	"errors"
	"fmt"
	"math"
	"time"
)

// Point는 뷰포트 좌표입니다.
type Point struct {
	X float64
	Y float64
}

// NotActionableError는 제한 시간 안에 요소가 조작 가능해지지 않았다는 뜻입니다.
//
// 마지막으로 관측한 상태를 담습니다. "요소를 찾을 수 없음"과 "모달에 가려짐"은
// 고칠 곳이 전혀 다르므로, 이 구분이 디버깅 시간을 크게 줄입니다.
type NotActionableError struct {
	Selector  string
	LastState string
	CoveredBy string
	Waited    time.Duration
}

func (e *NotActionableError) Error() string {
	detail := stateDescription(e.LastState)
	if e.LastState == "covered" && e.CoveredBy != "" {
		detail += fmt.Sprintf(" (<%s>에 가려짐)", e.CoveredBy)
	}
	return fmt.Sprintf("engine: %s가 %v 동안 조작 가능해지지 않음: %s",
		e.Selector, e.Waited.Round(time.Millisecond), detail)
}

func stateDescription(state string) string {
	switch state {
	case "missing":
		return "요소를 찾을 수 없음"
	case "hidden":
		return "display:none 또는 visibility:hidden"
	case "zero-size":
		return "크기가 0"
	case "disabled":
		return "비활성 상태"
	case "moving":
		return "애니메이션 중이라 위치가 계속 바뀜"
	case "offscreen":
		return "스크롤해도 뷰포트 밖"
	case "covered":
		return "다른 요소에 가려짐"
	case "":
		return "상태를 확인하지 못함"
	default:
		return state
	}
}

// actionability는 jsActionability의 반환값입니다.
type actionability struct {
	State string  `json:"state"`
	By    string  `json:"by"`
	X     float64 `json:"x"`
	Y     float64 `json:"y"`
}

// WaitReady는 요소가 조작 가능해질 때까지 기다리고 클릭 좌표를 돌려줍니다.
//
// 이것이 auto-wait의 실체입니다. 호출자가 sleep을 뿌리지 않아도 되는 이유는,
// 여기서 다섯 가지 조건을 만족할 때까지 되묻기 때문입니다.
//
// 돌려주는 좌표는 페이지 전체 기준입니다. 프레임 안이라면 그 프레임이 놓인
// 위치를 더합니다 — 프레임 안에서 잰 좌표를 그대로 마우스 이벤트에 쓰면
// 엉뚱한 곳이 눌립니다.
func (s *Session) WaitReady(ctx context.Context, selector string) (Point, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// 프레임 안이라면 위치를 다시 잽니다. 이 과정에서 iframe이 화면
	// 안으로 들어옵니다.
	if err := s.refreshFrameOffset(ctx); err != nil {
		return Point{}, err
	}

	started := time.Now()
	var last actionability

	for {
		var got actionability
		err := s.Call(ctx, jsActionability, []any{selector}, &got)
		// 우리 마감이 지났으면 CDP가 무슨 말을 했든 진단은 하나입니다 —
		// 요소가 조작 가능해지지 않았다는 것입니다. 여기서 CDP 오류를
		// 그대로 올리면 "Runtime.evaluate 시간 초과"가 나와서, 정작
		// 셀렉터가 왜 안 됐는지는 안 알려 주게 됩니다.
		if err != nil && !isStaleContext(err) && ctx.Err() == nil {
			return Point{}, err
		}
		if err == nil {
			last = got
			if got.State == "ready" {
				off := s.FrameOffset()
				return Point{X: got.X + off.X, Y: got.Y + off.Y}, nil
			}
		}

		select {
		case <-ctx.Done():
			return Point{}, &NotActionableError{
				Selector:  selector,
				LastState: last.State,
				CoveredBy: last.By,
				Waited:    time.Since(started),
			}
		case <-time.After(s.opts.pollInterval()):
		}
	}
}

// WaitFor는 요소가 DOM에 나타날 때까지 기다립니다.
// 조작 가능성까지 보지 않으므로, 값만 읽을 때 씁니다.
func (s *Session) WaitFor(ctx context.Context, selector string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	started := time.Now()
	for {
		var exists bool
		err := s.Call(ctx, jsExists, []any{selector}, &exists)
		// 마감이 지났으면 CDP 오류가 아니라 "안 나타났다"가 진단입니다.
		if err != nil && !isStaleContext(err) && ctx.Err() == nil {
			return err
		}
		if err == nil && exists {
			return nil
		}

		select {
		case <-ctx.Done():
			return &NotActionableError{
				Selector: selector, LastState: "missing", Waited: time.Since(started),
			}
		case <-time.After(s.opts.pollInterval()):
		}
	}
}

// --- 읽기 ---

// Text는 요소의 보이는 텍스트를 돌려줍니다. 나타날 때까지 기다립니다.
func (s *Session) Text(ctx context.Context, selector string) (string, error) {
	if err := s.WaitFor(ctx, selector); err != nil {
		return "", err
	}
	var out *string
	if err := s.Call(ctx, jsText, []any{selector}, &out); err != nil {
		return "", err
	}
	if out == nil {
		return "", fmt.Errorf("engine: %s가 사라짐", selector)
	}
	return *out, nil
}

// Attribute는 속성 값을 돌려줍니다. 속성이 없으면 ok가 false입니다.
func (s *Session) Attribute(ctx context.Context, selector, name string) (value string, ok bool, err error) {
	if err := s.WaitFor(ctx, selector); err != nil {
		return "", false, err
	}
	var out *string
	if err := s.Call(ctx, jsAttribute, []any{selector, name}, &out); err != nil {
		return "", false, err
	}
	if out == nil {
		return "", false, nil
	}
	return *out, true, nil
}

// Value는 입력 요소의 현재 값을 돌려줍니다.
func (s *Session) Value(ctx context.Context, selector string) (string, error) {
	if err := s.WaitFor(ctx, selector); err != nil {
		return "", err
	}
	var out *string
	if err := s.Call(ctx, jsValue, []any{selector}, &out); err != nil {
		return "", err
	}
	if out == nil {
		return "", fmt.Errorf("engine: %s에 value가 없음", selector)
	}
	return *out, nil
}

// --- 입력 ---

// Click은 요소가 조작 가능해지길 기다린 뒤 실제 마우스 이벤트로 클릭합니다.
//
// JS의 el.click()을 쓰지 않는 이유는 그렇게 만든 이벤트의 isTrusted가
// false이기 때문입니다. Input.dispatchMouseEvent는 브라우저 입력 파이프라인을
// 통과하므로 isTrusted가 true입니다.
//
// 이동 → 누름 → 뗌 순서로 보내는 것도 의도적입니다. 이동 없이 곧바로
// 누르면 hover 상태에 반응하는 UI가 동작하지 않습니다.
func (s *Session) Click(ctx context.Context, selector string) error {
	pt, err := s.WaitReady(ctx, selector)
	if err != nil {
		return err
	}
	return s.ClickAt(ctx, pt)
}

// ClickAt은 지정한 좌표를 클릭합니다.
//
// 사람 흉내가 켜져 있으면 곡선 궤적을 여러 mousemove로 나눠 보내고,
// 버튼을 사람 수준의 시간만큼 누르고 있습니다. 꺼져 있으면 좌표로
// 곧장 점프합니다 — 빠르지만 4층 계측에 바로 잡힙니다.
func (s *Session) ClickAt(ctx context.Context, pt Point) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if err := s.MoveTo(ctx, pt); err != nil {
		return err
	}

	down := map[string]any{
		"type": "mousePressed", "x": pt.X, "y": pt.Y,
		"button": "left", "buttons": 1, "clickCount": 1,
	}
	if err := s.mouseEvent(ctx, down); err != nil {
		return err
	}

	// 누르고 있는 시간. 0에 가까우면 그 자체가 신호입니다
	// (실측: 사람 72~99ms, 흉내 없는 엔진 2.8ms).
	if s.human != nil {
		if err := sleepCtx(ctx, s.human.dur(s.human.profile.ClickDwell)); err != nil {
			return err
		}
	}

	up := map[string]any{
		"type": "mouseReleased", "x": pt.X, "y": pt.Y,
		"button": "left", "buttons": 0, "clickCount": 1,
	}
	return s.mouseEvent(ctx, up)
}

// MoveTo는 커서를 옮깁니다. 사람 흉내가 켜져 있으면 궤적을 그립니다.
func (s *Session) MoveTo(ctx context.Context, pt Point) error {
	if s.human == nil {
		if err := s.mouseEvent(ctx, map[string]any{
			"type": "mouseMoved", "x": pt.X, "y": pt.Y,
			"button": "none", "buttons": 0,
		}); err != nil {
			return err
		}
		s.setCursor(pt)
		return nil
	}

	for _, st := range s.human.path(s.cursorPos(), pt) {
		if err := sleepCtx(ctx, st.Delay); err != nil {
			return err
		}
		if err := s.mouseEvent(ctx, map[string]any{
			"type": "mouseMoved", "x": st.X, "y": st.Y,
			"button": "none", "buttons": 0,
		}); err != nil {
			return err
		}
		s.setCursor(st.Point)
	}
	return nil
}

func (s *Session) mouseEvent(ctx context.Context, params map[string]any) error {
	if err := s.conn.Call(ctx, s.sessionID, "Input.dispatchMouseEvent", params, nil); err != nil {
		return fmt.Errorf("engine: 마우스 이벤트 %v: %w", params["type"], err)
	}
	return nil
}

func (s *Session) cursorPos() Point {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.cursor
}

func (s *Session) setCursor(p Point) {
	s.mu.Lock()
	s.cursor = p
	s.mu.Unlock()
}

// sleepCtx는 컨텍스트가 취소되면 곧바로 깨어나는 대기입니다.
func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return nil
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Fill은 입력 요소의 내용을 비우고 주어진 텍스트를 타이핑합니다.
//
// value를 JS로 덮어쓰지 않습니다. 그렇게 하면 키 이벤트가 발생하지 않아
// React 같은 프레임워크의 입력 핸들러가 반응하지 않고, 페이지 입장에서도
// 사람이 친 것과 구분됩니다.
func (s *Session) Fill(ctx context.Context, selector, text string) error {
	// JS로 포커스만 주지 않고 실제로 클릭합니다.
	//
	// 사람은 입력란을 클릭해서 포커스를 얻습니다. JS 포커스만 쓰면 그
	// 사이에 마우스가 전혀 움직이지 않아, 궤적 지표에 "목표 하나만 향해
	// 곧장 갔다"는 흔적이 남습니다 (실측에서 efficiency가 1.00이었습니다).
	if err := s.Click(ctx, selector); err != nil {
		return err
	}

	var ok bool
	if err := s.Call(ctx, jsSelectAll, []any{selector}, &ok); err != nil {
		return err
	}
	if !ok {
		return fmt.Errorf("engine: %s에 포커스할 수 없음", selector)
	}

	// 선택된 상태에서 타이핑하면 기존 내용이 대체됩니다.
	// 빈 문자열이면 선택 영역만 지웁니다.
	if text == "" {
		return s.pressKey(ctx, "Delete", "Delete", 46)
	}
	return s.Type(ctx, text)
}

// Type은 현재 포커스된 요소에 텍스트를 한 글자씩 입력합니다.
//
// 사람 흉내가 켜져 있으면 글자 사이 간격과 키를 누르고 있는 시간을
// 로그정규 분포에서 뽑습니다. 간격이 일정하면(표준편차 0) 그 자체가
// 기계의 증거입니다 — 실측에서 사람은 표준편차가 102~183ms였습니다.
func (s *Session) Type(ctx context.Context, text string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// 앞 글자를 누르고 있던 시간. 다음 글자까지의 대기를 계산할 때 씁니다.
	var prevDwell time.Duration

	for i, r := range text {
		// 이번 글자를 누르고 있을 시간을 먼저 뽑습니다.
		var dwell time.Duration
		if s.human != nil {
			dwell = s.human.dur(s.human.profile.KeyDwell)
		}

		if s.human != nil && i > 0 {
			// 사람 표본의 interval은 "누른 시점 사이"의 간격이라 앞 글자를
			// 누르고 있던 시간을 이미 포함합니다. 우리는 키를 뗀 뒤에
			// 기다리므로 그만큼을 빼야 합니다. 빼지 않으면 실제 간격이
			// interval + dwell이 되어 목표를 크게 넘습니다
			// (실측에서 목표 148ms인데 261ms가 나왔습니다).
			gap := s.human.dur(s.human.profile.KeyInterval) - prevDwell
			if err := sleepCtx(ctx, gap); err != nil {
				return err
			}
		}

		ch := string(r)
		// text를 실은 keyDown이 keydown → keypress → input을 만들어냅니다.
		down := map[string]any{
			"type": "keyDown", "text": ch, "unmodifiedText": ch, "key": ch,
		}
		if err := s.conn.Call(ctx, s.sessionID, "Input.dispatchKeyEvent", down, nil); err != nil {
			return fmt.Errorf("engine: %q 입력: %w", ch, err)
		}

		if err := sleepCtx(ctx, dwell); err != nil {
			return err
		}
		prevDwell = dwell

		up := map[string]any{"type": "keyUp", "key": ch}
		if err := s.conn.Call(ctx, s.sessionID, "Input.dispatchKeyEvent", up, nil); err != nil {
			return fmt.Errorf("engine: %q 입력 종료: %w", ch, err)
		}
	}
	return nil
}

// Press는 이름 있는 키 하나를 누릅니다 (예: "Enter", "Tab", "Escape").
func (s *Session) Press(ctx context.Context, key string) error {
	code, ok := namedKeys[key]
	if !ok {
		return fmt.Errorf("engine: 알 수 없는 키 %q", key)
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()
	return s.pressKey(ctx, key, code.code, code.windowsVirtualKeyCode)
}

type keySpec struct {
	code                  string
	windowsVirtualKeyCode int
}

// namedKeys는 지원하는 이름 있는 키입니다.
// 문자 입력은 Type을 쓰고, 여기에는 편집·이동 키만 둡니다.
var namedKeys = map[string]keySpec{
	"Enter":      {"Enter", 13},
	"Tab":        {"Tab", 9},
	"Escape":     {"Escape", 27},
	"Backspace":  {"Backspace", 8},
	"Delete":     {"Delete", 46},
	"ArrowUp":    {"ArrowUp", 38},
	"ArrowDown":  {"ArrowDown", 40},
	"ArrowLeft":  {"ArrowLeft", 37},
	"ArrowRight": {"ArrowRight", 39},
	"Home":       {"Home", 36},
	"End":        {"End", 35},
}

func (s *Session) pressKey(ctx context.Context, key, code string, vk int) error {
	down := map[string]any{
		"type": "rawKeyDown", "key": key, "code": code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk,
	}
	if err := s.conn.Call(ctx, s.sessionID, "Input.dispatchKeyEvent", down, nil); err != nil {
		return fmt.Errorf("engine: %s 누름: %w", key, err)
	}
	up := map[string]any{
		"type": "keyUp", "key": key, "code": code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk,
	}
	if err := s.conn.Call(ctx, s.sessionID, "Input.dispatchKeyEvent", up, nil); err != nil {
		return fmt.Errorf("engine: %s 뗌: %w", key, err)
	}
	return nil
}

// ErrNoSession은 세션이 준비되지 않았다는 뜻입니다.
var ErrNoSession = errors.New("engine: 세션이 없음")

// Think는 동작 사이에 사람 같은 간격을 둡니다.
//
// 사람은 클릭하고 곧바로 다음 동작으로 넘어가지 않습니다. 읽고, 판단하고,
// 그동안 커서가 손 밑에서 미세하게 흘러갑니다.
//
// 이 간격이 계측에서 가장 크게 벌어지는 항목입니다 — 사람은 같은 작업에
// 7초 넘게 쓰는데 엔진은 1초에 끝냅니다. 그 차이는 궤적 생성으로는 메울 수
// 없고, 실제로 쉬어야 메워집니다.
//
// 자동으로 끼워 넣지 않는 이유는 비용 때문입니다. 모든 동작 앞에 넣으면
// 테스트 한 벌이 몇 배로 느려집니다. 어디서 쉴지는 호출자가 정합니다.
// Glance는 이미 정한 것을 실행하기 전의 짧은 간격입니다.
//
// 읽을 것이 없는 이동에 씁니다 — 목록에서 이미 고른 항목의 상세로
// 넘어가거나, 보고 있던 페이지의 버튼을 누를 때입니다.
//
// Think와 나눈 이유는 실측입니다. 사람은 판단할 것이 남았을 때만
// 흔들리고, 이미 정한 것을 누를 때는 0.58~0.90초로 거의 일정했습니다.
// 모든 이동에 Think를 넣으면 그 구간이 사람보다 세 배 느려지고 폭도
// 열 배 넓어집니다 — 랜덤화가 과한 것이 오히려 신호가 됩니다.
//
//	s.Click(ctx, "#목록항목")
//	s.Think(ctx)             // 상세를 읽습니다
//	s.Glance(ctx)            // 신청하기를 누르기 전
//	s.Click(ctx, "#신청하기")
func (s *Session) Glance(ctx context.Context) error {
	if s.human == nil {
		return nil
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// 배회는 넣지 않습니다. 이 구간은 짧고 목적이 분명해서, 사람도
	// 커서를 흘리지 않고 바로 다음 목표로 갑니다.
	return sleepCtx(ctx, s.human.dur(s.human.profile.GlanceTime))
}

func (s *Session) Think(ctx context.Context) error {
	if s.human == nil {
		return nil
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	total := s.human.dur(s.human.profile.ThinkTime)
	deadline := time.Now().Add(total)

	for {
		remaining := time.Until(deadline)
		if remaining <= 0 {
			return nil
		}
		gap := min(s.human.dur(s.human.profile.IdleStep), remaining)
		if err := sleepCtx(ctx, gap); err != nil {
			return err
		}

		// 목적 없는 미세 이동. 목표를 향하지 않으므로 경로 효율이 떨어지고,
		// 그것이 사람 세션의 특징입니다.
		if err := s.driftCursor(ctx); err != nil {
			return err
		}
	}
}

// driftCursor는 현재 위치에서 커서를 조금 흘립니다.
func (s *Session) driftCursor(ctx context.Context) error {
	drift := s.human.profile.IdleDriftPx
	if drift <= 0 {
		return nil
	}
	at := s.cursorPos()
	dx, dy := s.human.driftStep()
	to := Point{
		X: math.Max(1, at.X+dx),
		Y: math.Max(1, at.Y+dy),
	}
	if err := s.mouseEvent(ctx, map[string]any{
		"type": "mouseMoved", "x": to.X, "y": to.Y,
		"button": "none", "buttons": 0,
	}); err != nil {
		return err
	}
	s.setCursor(to)
	return nil
}
