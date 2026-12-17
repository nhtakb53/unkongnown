package engine

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// 실제 E2E 테스트에 필요한 조작들입니다. 클릭·입력·읽기만으로는 폼 하나도
// 제대로 다루지 못합니다.

// --- 상태 조회 ---

// Count는 셀렉터에 맞는 요소 수를 셉니다. 기다리지 않습니다.
func (s *Session) Count(ctx context.Context, selector string) (int, error) {
	var n int
	err := s.Call(ctx, jsCount, []any{selector}, &n)
	return n, err
}

// IsVisible은 요소가 눈에 보이는지 봅니다. 기다리지 않습니다.
//
// 조작 가능성(가림·안정성)까지 보려면 WaitReady를 쓰세요.
func (s *Session) IsVisible(ctx context.Context, selector string) (bool, error) {
	var ok bool
	err := s.Call(ctx, jsVisible, []any{selector}, &ok)
	return ok, err
}

// IsEnabled는 요소가 비활성 상태가 아닌지 봅니다. 기다리지 않습니다.
func (s *Session) IsEnabled(ctx context.Context, selector string) (bool, error) {
	var ok bool
	err := s.Call(ctx, jsEnabled, []any{selector}, &ok)
	return ok, err
}

// IsChecked는 체크박스·라디오의 상태를 돌려줍니다.
func (s *Session) IsChecked(ctx context.Context, selector string) (bool, error) {
	if err := s.WaitFor(ctx, selector); err != nil {
		return false, err
	}
	var out *bool
	if err := s.Call(ctx, jsChecked, []any{selector}, &out); err != nil {
		return false, err
	}
	if out == nil {
		return false, fmt.Errorf("engine: %s는 체크 가능한 요소가 아닙니다", selector)
	}
	return *out, nil
}

// Texts는 셀렉터에 맞는 모든 요소의 텍스트를 돌려줍니다.
// 목록 항목을 한 번에 읽을 때 씁니다.
func (s *Session) Texts(ctx context.Context, selector string) ([]string, error) {
	var out []string
	err := s.Call(ctx, jsTextAll, []any{selector}, &out)
	return out, err
}

// --- 조작 ---

// Hover는 요소 위로 커서를 옮깁니다.
//
// 마우스를 올려야 나타나는 메뉴나 툴팁을 다룰 때 씁니다. 사람 흉내가
// 켜져 있으면 클릭과 같은 곡선 궤적으로 접근합니다.
func (s *Session) Hover(ctx context.Context, selector string) error {
	pt, err := s.WaitReady(ctx, selector)
	if err != nil {
		return err
	}
	return s.MoveTo(ctx, pt)
}

// Check는 체크박스·라디오를 켭니다. 이미 켜져 있으면 아무것도 하지 않습니다.
//
// 상태를 먼저 보는 이유는 멱등성 때문입니다. 무조건 클릭하면 이미 켜진
// 것을 꺼버립니다.
func (s *Session) Check(ctx context.Context, selector string) error {
	return s.setChecked(ctx, selector, true)
}

// Uncheck는 체크박스를 끕니다. 이미 꺼져 있으면 아무것도 하지 않습니다.
func (s *Session) Uncheck(ctx context.Context, selector string) error {
	return s.setChecked(ctx, selector, false)
}

func (s *Session) setChecked(ctx context.Context, selector string, want bool) error {
	current, err := s.IsChecked(ctx, selector)
	if err != nil {
		return err
	}
	if current == want {
		return nil
	}
	if err := s.Click(ctx, selector); err != nil {
		return err
	}

	// 클릭이 실제로 상태를 바꿨는지 확인합니다. 라디오를 끄려 하거나
	// 핸들러가 되돌리는 경우를 조용히 넘기지 않기 위해서입니다.
	after, err := s.IsChecked(ctx, selector)
	if err != nil {
		return err
	}
	if after != want {
		return fmt.Errorf("engine: %s를 클릭했으나 상태가 %v로 바뀌지 않음", selector, want)
	}
	return nil
}

// selectResult는 jsSelectOption의 반환값입니다.
type selectResult struct {
	OK        bool     `json:"ok"`
	Reason    string   `json:"reason"`
	Available []string `json:"available"`
	Selected  []string `json:"selected"`
}

// Select는 <select>에서 값 또는 라벨로 옵션을 고릅니다.
//
// 여러 값을 주면 다중 선택 목록에서 모두 고릅니다.
//
// 여기서 발생하는 change 이벤트는 isTrusted가 false입니다. 네이티브
// 드롭다운은 OS가 그리는 창이라 CDP 입력 이벤트가 닿지 않기 때문이며,
// 다른 자동화 도구도 같은 한계를 갖습니다.
func (s *Session) Select(ctx context.Context, selector string, values ...string) error {
	if len(values) == 0 {
		return errors.New("engine: 고를 값을 하나 이상 주세요")
	}
	if err := s.WaitFor(ctx, selector); err != nil {
		return err
	}

	var res selectResult
	if err := s.Call(ctx, jsSelectOption, []any{selector, values}, &res); err != nil {
		return err
	}
	if res.OK {
		return nil
	}

	switch res.Reason {
	case "missing":
		return fmt.Errorf("engine: %s가 사라짐", selector)
	case "not-select":
		return fmt.Errorf("engine: %s는 <select>가 아닙니다", selector)
	case "no-match":
		return fmt.Errorf("engine: %s에 %v와 맞는 옵션이 없음 (가능한 값: %s)",
			selector, values, strings.Join(res.Available, ", "))
	default:
		return fmt.Errorf("engine: %s 선택 실패: %s", selector, res.Reason)
	}
}

// --- 내비게이션을 일으키는 조작 ---

// ClickAndWait은 클릭한 뒤 그로 인해 일어나는 페이지 이동을 기다립니다.
//
// 링크나 폼 제출 버튼처럼 클릭이 이동을 일으키는 경우, 그냥 Click하면
// 이동이 끝나기 전에 다음 줄이 실행되어 이전 페이지를 보게 됩니다.
//
// 이동 구독을 클릭 *이전에* 걸어야 이벤트를 놓치지 않습니다.
func (s *Session) ClickAndWait(ctx context.Context, selector string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	events, unsubscribe := s.conn.Subscribe("Page.loadEventFired")
	defer unsubscribe()

	if err := s.Click(ctx, selector); err != nil {
		return err
	}

	select {
	case <-events:
		// 문서가 바뀌었으므로 격리 세계는 사라졌습니다.
		s.invalidateWorld()
		return nil
	case <-s.conn.Done():
		return errors.New("engine: 이동 대기 중 연결이 끊김")
	case <-ctx.Done():
		return fmt.Errorf("engine: %s 클릭 후 이동이 일어나지 않음: %w", selector, ctx.Err())
	}
}

// --- 화면 ---

// Screenshot은 현재 보이는 화면을 PNG로 찍습니다.
//
// 테스트가 실패했을 때 무엇이 화면에 있었는지 남기는 용도입니다.
// 3층 프로브에 걸리지 않는 것은 실측으로 확인했습니다.
func (s *Session) Screenshot(ctx context.Context) ([]byte, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var res struct {
		Data string `json:"data"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "Page.captureScreenshot",
		map[string]any{"format": "png"}, &res); err != nil {
		return nil, fmt.Errorf("engine: 스크린샷: %w", err)
	}

	out, err := base64.StdEncoding.DecodeString(res.Data)
	if err != nil {
		return nil, fmt.Errorf("engine: 스크린샷 디코드: %w", err)
	}
	return out, nil
}

// --- 파일 업로드 ---

// Upload는 <input type="file">에 파일을 붙입니다.
//
// 실제 파일 선택 창은 OS가 그리는 것이라 CDP 입력 이벤트가 닿지 않습니다.
// 대신 DOM.setFileInputFiles로 입력 요소에 직접 파일을 지정합니다.
// 브라우저는 이때 change 이벤트를 정상적으로 발생시킵니다.
//
// 파일 존재 여부를 먼저 확인합니다. CDP가 내는 오류는 어느 경로가
// 문제인지 알려주지 않아 디버깅이 어렵습니다.
func (s *Session) Upload(ctx context.Context, selector string, paths ...string) error {
	if len(paths) == 0 {
		return errors.New("engine: 올릴 파일을 하나 이상 주세요")
	}

	abs := make([]string, len(paths))
	for i, p := range paths {
		a, err := filepath.Abs(p)
		if err != nil {
			return fmt.Errorf("engine: %s 경로 해석: %w", p, err)
		}
		if _, err := os.Stat(a); err != nil {
			return fmt.Errorf("engine: 올릴 파일을 찾을 수 없음: %w", err)
		}
		abs[i] = a
	}

	if err := s.WaitFor(ctx, selector); err != nil {
		return err
	}

	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	nodeID, err := s.nodeID(ctx, selector)
	if err != nil {
		return err
	}
	if err := s.conn.Call(ctx, s.sessionID, "DOM.setFileInputFiles", map[string]any{
		"files":  abs,
		"nodeId": nodeID,
	}, nil); err != nil {
		return fmt.Errorf("engine: %s에 파일 지정: %w", selector, err)
	}
	return nil
}

// nodeID는 셀렉터에 맞는 요소의 DOM 노드 식별자를 찾습니다.
//
// 대부분의 조작은 격리 세계에서 JS로 처리하지만, 파일 지정처럼 CDP가
// 노드 식별자를 요구하는 경우가 있습니다.
func (s *Session) nodeID(ctx context.Context, selector string) (int, error) {
	if err := s.enableDOM(ctx); err != nil {
		return 0, fmt.Errorf("engine: DOM.enable: %w", err)
	}

	var doc struct {
		Root struct {
			NodeID int `json:"nodeId"`
		} `json:"root"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "DOM.getDocument",
		map[string]any{"depth": 0}, &doc); err != nil {
		return 0, fmt.Errorf("engine: DOM.getDocument: %w", err)
	}

	var found struct {
		NodeID int `json:"nodeId"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "DOM.querySelector", map[string]any{
		"nodeId": doc.Root.NodeID, "selector": selector,
	}, &found); err != nil {
		return 0, fmt.Errorf("engine: %s 노드 조회: %w", selector, err)
	}
	if found.NodeID == 0 {
		return 0, fmt.Errorf("engine: %s를 찾을 수 없음", selector)
	}
	return found.NodeID, nil
}

// WaitForText는 요소의 텍스트에 want가 나타날 때까지 기다립니다.
//
// 비동기 갱신을 기다릴 때 씁니다. 값을 한 번 읽고 마는 대신 되묻기
// 때문에, 클릭 직후 아직 반영되지 않은 값을 보고 실패하는 일이 없습니다.
func (s *Session) WaitForText(ctx context.Context, selector, want string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var last string
	for {
		got, err := s.Text(ctx, selector)
		if err != nil && !isStaleContext(err) {
			return err
		}
		if err == nil {
			last = got
			if strings.Contains(got, want) {
				return nil
			}
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("engine: %s에 %q가 나타나지 않음 (마지막: %q): %w",
				selector, want, last, ctx.Err())
		case <-time.After(s.opts.pollInterval()):
		}
	}
}
