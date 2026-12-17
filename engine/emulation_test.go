package engine

import (
	"fmt"
	"net/http"
	"testing"
)

// --- 실행 중 뷰포트 변경 ---

// TestSetViewportChangesLayout은 화면 크기를 바꾸면 페이지가 반응하는지
// 봅니다. 반응형 검증의 기본입니다.
func TestSetViewportChangesLayout(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<style>
#좁을때 { display: none }
@media (max-width: 500px) { #좁을때 { display: block } #넓을때 { display: none } }
</style>
<h1 id="t">반응형</h1>
<div id="좁을때">모바일</div>
<div id="넓을때">데스크톱</div>`)
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("대기: %v", err)
	}

	if err := s.SetViewport(ctx, Viewport{Width: 390, Height: 844}); err != nil {
		t.Fatalf("SetViewport: %v", err)
	}
	narrow, err := s.IsVisible(ctx, "#좁을때")
	if err != nil {
		t.Fatalf("IsVisible: %v", err)
	}
	if !narrow {
		t.Error("390px인데 모바일 요소가 안 보임")
	}

	if err := s.SetViewport(ctx, Viewport{Width: 1440, Height: 900}); err != nil {
		t.Fatalf("SetViewport: %v", err)
	}
	wide, err := s.IsVisible(ctx, "#넓을때")
	if err != nil {
		t.Fatalf("IsVisible: %v", err)
	}
	if !wide {
		t.Error("1440px인데 데스크톱 요소가 안 보임")
	}
	if stillNarrow, _ := s.IsVisible(ctx, "#좁을때"); stillNarrow {
		t.Error("넓혔는데 모바일 요소가 아직 보임")
	}
}

// TestSetViewportRejectsBadSize는 이상한 크기를 조용히 받아들이지
// 않는지 봅니다. 0을 넣으면 화면이 사라집니다.
func TestSetViewportRejectsBadSize(t *testing.T) {
	s, ctx := newSession(t)

	for _, vp := range []Viewport{{}, {Width: 100}, {Height: 100}, {Width: -1, Height: 100}} {
		if err := s.SetViewport(ctx, vp); err == nil {
			t.Errorf("%+v를 받아들임", vp)
		}
	}
}

// TestClearViewportRestoresRealSize는 되돌리기가 되는지 봅니다.
//
// 화면 기하를 덮어쓰면 4층 지문에 드러납니다. 지문을 재기 전에
// 되돌릴 수 있어야 합니다.
func TestClearViewportRestoresRealSize(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">크기</h1>`)
	})
	url := newHTTPFixture(t, mux)
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	var before int
	if err := s.Eval(ctx, "innerWidth", &before); err != nil {
		t.Fatalf("Eval: %v", err)
	}

	if err := s.SetViewport(ctx, Viewport{Width: 333, Height: 555}); err != nil {
		t.Fatalf("SetViewport: %v", err)
	}
	var during int
	_ = s.Eval(ctx, "innerWidth", &during)
	if during != 333 {
		t.Errorf("설정 후 innerWidth = %d, want 333", during)
	}

	if err := s.ClearViewport(ctx); err != nil {
		t.Fatalf("ClearViewport: %v", err)
	}
	var after int
	_ = s.Eval(ctx, "innerWidth", &after)
	if after == 333 {
		t.Error("되돌렸는데 덮어쓴 값이 그대로")
	}
	if after != before {
		t.Logf("되돌린 폭 %d (원래 %d) — 창 크기가 바뀌었을 수 있습니다", after, before)
	}
}
