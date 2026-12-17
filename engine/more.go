package engine

import (
	"context"
	"encoding/base64"
	"fmt"
)

// 나머지 조작들.
//
// 자주 쓰지는 않지만 없으면 우회해야 하는 것들입니다. 우회하면 대개
// Eval로 JS를 직접 부르게 되는데, 그러면 사람이 하는 조작과 달라집니다 —
// JS로 부른 클릭에는 마우스가 없고 신뢰 이벤트도 아닙니다.

// jsFocus는 요소에 초점을 줍니다.
const jsFocus = `(sel) => {
	const el = document.querySelector(sel);
	if (!el) return "missing";
	el.focus();
	return document.activeElement === el ? "ok" : "refused";
}`

// Focus는 요소에 초점을 줍니다.
//
// 키보드 조작 전에 씁니다. Fill은 알아서 초점을 주므로 보통은 필요
// 없지만, Press로 단축키를 보낼 대상을 정할 때 필요합니다.
func (s *Session) Focus(ctx context.Context, selector string) error {
	if _, err := s.WaitReady(ctx, selector); err != nil {
		return err
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var res string
	if err := s.Call(ctx, jsFocus, []any{selector}, &res); err != nil {
		return err
	}
	switch res {
	case "ok":
		return nil
	case "missing":
		// WaitReady가 먼저 거르므로 보통은 여기 안 옵니다. 그 사이에
		// 요소가 사라지는 경우를 위한 방어입니다 — 확정적으로 만들
		// 수 없어 시험으로는 덮지 못했습니다.
		return fmt.Errorf("engine: %s를 찾을 수 없습니다", selector)
	default:
		// focus()를 불렀는데 안 잡히는 것은 초점을 받을 수 없는
		// 요소이기 때문입니다. 조용히 넘어가면 다음 키가 엉뚱한 데로
		// 갑니다.
		return fmt.Errorf("engine: %s가 초점을 받지 않습니다 "+
			"(tabindex 없는 요소일 수 있습니다)", selector)
	}
}

// Blur는 현재 초점을 뗍니다.
//
// 폼 검증이 blur에서 도는 경우가 많아, 입력 뒤에 떼야 오류 메시지가
// 나타납니다.
func (s *Session) Blur(ctx context.Context) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var ignored any
	return s.Eval(ctx, `(() => {
		if (document.activeElement && document.activeElement.blur) {
			document.activeElement.blur();
		}
		return 1;
	})()`, &ignored)
}

// jsScrollTo는 요소를 화면 안으로 옮기고 멈출 때까지 기다립니다.
const jsScrollTo = `(sel) => {
	const el = document.querySelector(sel);
	if (!el) return null;
	el.scrollIntoView({block: "center", inline: "center", behavior: "instant"});
	const r = el.getBoundingClientRect();
	return {x: r.left + r.width / 2, y: r.top + r.height / 2};
}`

// ScrollTo는 요소가 보이도록 스크롤합니다.
//
// Click은 알아서 스크롤하므로 보통은 필요 없습니다. 무한 스크롤 목록에서
// 다음 묶음을 부르거나, 화면 밖 요소가 화면에 들어왔을 때의 모습을
// 확인할 때 씁니다.
func (s *Session) ScrollTo(ctx context.Context, selector string) error {
	if err := s.WaitFor(ctx, selector); err != nil {
		return err
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var pt *Point
	if err := s.Call(ctx, jsScrollTo, []any{selector}, &pt); err != nil {
		return err
	}
	if pt == nil {
		// WaitFor 뒤에 사라진 경우입니다. 위와 같은 방어입니다.
		return fmt.Errorf("engine: %s를 찾을 수 없습니다", selector)
	}
	return nil
}

// DragTo는 한 요소를 다른 요소 위로 끌어다 놓습니다.
//
// 사람처럼 움직입니다 — 누르고, 곡선을 그리며 가고, 뗍니다. 중간 이동을
// 빼면 목록 정렬 같은 것이 대개 동작하지 않습니다. 라이브러리들이
// 드래그 중인지 판단할 때 이동 이벤트를 보기 때문입니다.
//
// HTML5 드래그 앤 드롭(draggable 속성)은 이것으로 안 되는 경우가
// 있습니다. 그쪽은 브라우저가 별도 이벤트를 쏘는데, 마우스 이벤트만으로
// 흉내 내면 라이브러리에 따라 반응하지 않습니다.
func (s *Session) DragTo(ctx context.Context, fromSelector, toSelector string) error {
	from, err := s.WaitReady(ctx, fromSelector)
	if err != nil {
		return fmt.Errorf("engine: 끌 대상 %s: %w", fromSelector, err)
	}
	to, err := s.WaitReady(ctx, toSelector)
	if err != nil {
		return fmt.Errorf("engine: 놓을 곳 %s: %w", toSelector, err)
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if err := s.MoveTo(ctx, from); err != nil {
		return err
	}
	err = s.mouseEvent(ctx, map[string]any{
		"type": "mousePressed", "x": from.X, "y": from.Y,
		"button": "left", "buttons": 1, "clickCount": 1,
	})
	if err != nil {
		return fmt.Errorf("engine: 누르기: %w", err)
	}
	// 누른 채로 갑니다. MoveTo가 사람 궤적을 그려 줍니다.
	if err := s.MoveTo(ctx, to); err != nil {
		return fmt.Errorf("engine: 끌고 가기: %w", err)
	}
	err = s.mouseEvent(ctx, map[string]any{
		"type": "mouseReleased", "x": to.X, "y": to.Y,
		"button": "left", "buttons": 0, "clickCount": 1,
	})
	if err != nil {
		return fmt.Errorf("engine: 놓기: %w", err)
	}
	return nil
}

// jsSelectText는 요소 안의 글을 선택합니다.
const jsSelectText = `(sel) => {
	const el = document.querySelector(sel);
	if (!el) return "missing";

	// 입력 칸은 자기 방식이 따로 있습니다.
	if (el.select && (el.tagName === "INPUT" || el.tagName === "TEXTAREA")) {
		el.focus();
		el.select();
		return el.value;
	}
	const range = document.createRange();
	range.selectNodeContents(el);
	const sel2 = window.getSelection();
	sel2.removeAllRanges();
	sel2.addRange(range);
	return sel2.toString();
}`

// SelectText는 요소 안의 글을 선택합니다.
//
// 선택된 글을 돌려줍니다. 복사 동작을 확인하거나, 선택 뒤에 덮어써
// 입력할 때 씁니다.
func (s *Session) SelectText(ctx context.Context, selector string) (string, error) {
	if err := s.WaitFor(ctx, selector); err != nil {
		return "", err
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var out string
	if err := s.Call(ctx, jsSelectText, []any{selector}, &out); err != nil {
		return "", err
	}
	if out == "missing" {
		// WaitFor 뒤에 사라진 경우입니다. 위와 같은 방어입니다.
		return "", fmt.Errorf("engine: %s를 찾을 수 없습니다", selector)
	}
	return out, nil
}

// PDF는 현재 페이지를 PDF로 만듭니다.
//
// 헤드리스에서만 됩니다. 화면 있는 창에서는 CDP가 거부합니다 — 그때는
// 오류를 그대로 올립니다. 조용히 빈 파일을 돌려주면 리포트 검증이
// 통과한 척하게 됩니다.
func (s *Session) PDF(ctx context.Context) ([]byte, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var res struct {
		Data string `json:"data"`
	}
	err := s.conn.Call(ctx, s.sessionID, "Page.printToPDF", map[string]any{
		"printBackground": true,
	}, &res)
	if err != nil {
		return nil, fmt.Errorf("engine: PDF 만들기: %w", err)
	}
	out, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return nil, fmt.Errorf("engine: PDF 디코드: %w", err)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("engine: PDF가 비어 있습니다")
	}
	return out, nil
}
