package engine

import (
	"strings"
	"sync"
	"testing"
)

// iframe 조작. 격리 세계가 프레임마다 따로라는 점과, 좌표계가 다르다는
// 점이 핵심입니다.

func TestFrameReadsInnerContent(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	// 부모에서는 프레임 안 요소가 안 보여야 합니다. DOM이 분리되어 있습니다.
	if n, _ := s.Count(ctx, "#inner-button"); n != 0 {
		t.Errorf("부모에서 프레임 안 요소가 보임 (%d개)", n)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	if !f.IsFrame() {
		t.Error("파생 세션인데 IsFrame이 거짓")
	}

	title, err := f.Text(ctx, "#inner-title")
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if title != "프레임 안" {
		t.Errorf("Text = %q", title)
	}
}

// TestFrameClickHitsCorrectSpot은 좌표 변환이 맞는지 확인합니다.
//
// 프레임 안 좌표를 그대로 쓰면 페이지 왼쪽 위 근처를 누르게 되어
// 버튼이 안 눌립니다. 이 테스트가 그 실수를 잡습니다.
func TestFrameClickHitsCorrectSpot(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}

	if got, _ := f.Text(ctx, "#inner-result"); got != "아직" {
		t.Fatalf("초기 상태가 %q", got)
	}
	if err := f.Click(ctx, "#inner-button"); err != nil {
		t.Fatalf("Click: %v", err)
	}

	got, err := f.Text(ctx, "#inner-result")
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	// 좌표가 틀렸으면 "아직"인 채로 남습니다.
	if got != "눌림:true" {
		t.Errorf("#inner-result = %q, want 눌림:true (좌표 변환 실패로 보임)", got)
	}
}

// TestFrameOffsetIncludesBorderAndPadding은 오프셋이 테두리와 패딩까지
// 포함하는지 확인합니다. 픽스처의 iframe은 테두리 4px, 패딩 6px입니다.
func TestFrameOffsetIncludesBorderAndPadding(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}

	// iframe 상자의 바깥 모서리 위치를 부모에서 직접 잽니다.
	var box struct {
		X float64 `json:"x"`
		Y float64 `json:"y"`
	}
	if err := s.Call(ctx, `(sel) => {
	  const r = document.querySelector(sel).getBoundingClientRect();
	  return { x: r.left, y: r.top };
	}`, []any{"#inner"}, &box); err != nil {
		t.Fatalf("상자 위치: %v", err)
	}

	off := f.FrameOffset()
	// 콘텐츠 원점은 상자 모서리보다 테두리+패딩(10px)만큼 안쪽입니다.
	if dx := off.X - box.X; dx < 9 || dx > 11 {
		t.Errorf("X 오프셋 차이 = %.1f, want 10 안팎 (테두리 4 + 패딩 6)", dx)
	}
	if dy := off.Y - box.Y; dy < 9 || dy > 11 {
		t.Errorf("Y 오프셋 차이 = %.1f, want 10 안팎", dy)
	}
}

func TestFrameFillTypesIntoInnerField(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	if err := f.Fill(ctx, "#inner-field", "안쪽입력"); err != nil {
		t.Fatalf("Fill: %v", err)
	}

	got, err := f.Value(ctx, "#inner-field")
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if got != "안쪽입력" {
		t.Errorf("value = %q", got)
	}
}

// TestFrameIsolationFromParent는 프레임과 부모가 서로의 전역을 보지
// 못하는지 확인합니다.
func TestFrameIsolationFromParent(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}

	var parentTitle, frameTitle string
	if err := s.Eval(ctx, "document.title", &parentTitle); err != nil {
		t.Fatalf("부모 Eval: %v", err)
	}
	if err := f.Eval(ctx, "document.title", &frameTitle); err != nil {
		t.Fatalf("프레임 Eval: %v", err)
	}

	if parentTitle != "unkongnown fixture" {
		t.Errorf("부모 title = %q", parentTitle)
	}
	if frameTitle != "inner" {
		t.Errorf("프레임 title = %q — 부모 컨텍스트에서 평가된 것으로 보임", frameTitle)
	}
}

// TestFrameCloseDoesNotKillBrowser는 파생 세션을 닫아도 원래 세션이
// 멀쩡한지 확인합니다. 연결과 브라우저를 공유하기 때문입니다.
func TestFrameCloseDoesNotKillBrowser(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("파생 Close: %v", err)
	}

	// 원래 세션이 계속 동작해야 합니다.
	if title, err := s.Title(ctx); err != nil || title != "unkongnown fixture" {
		t.Errorf("파생 Close 후 부모가 죽음: title=%q err=%v", title, err)
	}
}

func TestFrameRejectsNonFrameElement(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	_, err := s.Frame(ctx, "#heading")
	if err == nil {
		t.Fatal("iframe이 아닌데 성공함")
	}
	if !strings.Contains(err.Error(), "프레임을 담고 있지 않") {
		t.Errorf("오류가 구체적이지 않음: %v", err)
	}
}

// TestFrameConcurrentUseIsRaceFree는 같은 프레임 세션을 여러 goroutine에서
// 써도 안전한지 확인합니다.
//
// 조작 직전마다 프레임 위치를 다시 재는데, 그 갱신과 읽기가 겹치면
// 경합입니다. 순차 테스트로는 잡히지 않습니다.
func TestFrameConcurrentUseIsRaceFree(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	f, err := s.Frame(ctx, "#inner")
	if err != nil {
		t.Fatalf("Frame: %v", err)
	}

	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := f.WaitReady(ctx, "#inner-button"); err != nil {
				t.Errorf("WaitReady: %v", err)
			}
			_ = f.FrameOffset()
		}()
	}
	wg.Wait()
}
