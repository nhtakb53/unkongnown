package engine

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 새 탭과 팝업. SSO 로그인이나 결제처럼 새 창이 열리는 흐름을 다루려면
// 필요합니다. 창이 열리는 순간 원래 세션은 손쓸 방법이 없습니다.

func TestExpectPopupAttachesToNewTab(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	popup, err := s.ExpectPopup(ctx, func() error {
		return s.Click(ctx, "#popup")
	})
	if err != nil {
		t.Fatalf("ExpectPopup: %v", err)
	}
	defer popup.Close()

	if !popup.IsPage() {
		t.Error("팝업 세션인데 IsPage가 거짓")
	}
	if popup.TargetID() == s.TargetID() {
		t.Error("팝업이 원래 탭과 같은 타깃")
	}

	// 팝업은 about:blank로 열렸다 실제 주소로 이동합니다.
	// 기다리지 않고 읽으면 빈 페이지를 봅니다.
	if err := popup.WaitForLoad(ctx); err != nil {
		t.Fatalf("WaitForLoad: %v", err)
	}

	title, err := popup.Title(ctx)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if title != "inner" {
		t.Errorf("팝업 title = %q, want inner", title)
	}
}

// TestPopupIsIndependentlyOperable은 팝업에서 조작이 원래 탭과 섞이지
// 않는지 확인합니다. 두 탭이 같은 WebSocket에 다중화되어 있으므로
// 세션 식별자가 제대로 갈려야 합니다.
func TestPopupIsIndependentlyOperable(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	popup, err := s.ExpectPopup(ctx, func() error {
		return s.Click(ctx, "#popup")
	})
	if err != nil {
		t.Fatalf("ExpectPopup: %v", err)
	}
	defer popup.Close()
	if err := popup.WaitForLoad(ctx); err != nil {
		t.Fatalf("WaitForLoad: %v", err)
	}

	// 팝업에서 조작합니다.
	if err := popup.Click(ctx, "#inner-button"); err != nil {
		t.Fatalf("팝업 Click: %v", err)
	}
	if got, _ := popup.Text(ctx, "#inner-result"); got != "눌림:true" {
		t.Errorf("팝업 #inner-result = %q", got)
	}

	// 원래 탭은 그대로여야 합니다.
	if got, _ := s.Text(ctx, "#result"); got != "아직" {
		t.Errorf("원래 탭이 영향받음: #result = %q", got)
	}
	if title, _ := s.Title(ctx); title != "unkongnown fixture" {
		t.Errorf("원래 탭 title = %q", title)
	}
}

func TestNewPageOpensBlankTab(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	before, err := s.Pages(ctx)
	if err != nil {
		t.Fatalf("Pages: %v", err)
	}

	page, err := s.NewPage(ctx)
	if err != nil {
		t.Fatalf("NewPage: %v", err)
	}
	defer page.Close()

	after, err := s.Pages(ctx)
	if err != nil {
		t.Fatalf("Pages: %v", err)
	}
	if len(after) != len(before)+1 {
		t.Errorf("탭 수 %d → %d, 하나 늘어야 함", len(before), len(after))
	}

	// 새 탭에서 독립적으로 이동할 수 있어야 합니다.
	url := newFixture(t)
	if err := page.Navigate(ctx, url); err != nil {
		t.Fatalf("새 탭 Navigate: %v", err)
	}
	if title, _ := page.Title(ctx); title != "unkongnown fixture" {
		t.Errorf("새 탭 title = %q", title)
	}
}

// TestPageCloseClosesOnlyThatTab은 탭을 닫아도 브라우저가 살아 있는지
// 확인합니다. 세션 종류를 구분하지 않으면 팝업을 닫을 때 전부 죽습니다.
func TestPageCloseClosesOnlyThatTab(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	page, err := s.NewPage(ctx)
	if err != nil {
		t.Fatalf("NewPage: %v", err)
	}
	before, _ := s.Pages(ctx)

	if err := page.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	after, err := s.Pages(ctx)
	if err != nil {
		t.Fatalf("Close 후 Pages: %v (브라우저가 죽은 것으로 보임)", err)
	}
	if len(after) != len(before)-1 {
		t.Errorf("탭 수 %d → %d, 하나 줄어야 함", len(before), len(after))
	}

	// 원래 세션이 계속 동작해야 합니다.
	if title, err := s.Title(ctx); err != nil || title != "unkongnown fixture" {
		t.Errorf("탭 닫기 후 원래 세션이 죽음: title=%q err=%v", title, err)
	}
}

func TestPagesListsOnlyPages(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	pages, err := s.Pages(ctx)
	if err != nil {
		t.Fatalf("Pages: %v", err)
	}
	if len(pages) == 0 {
		t.Fatal("탭이 하나도 없음")
	}
	for _, p := range pages {
		if p.Type != "page" {
			t.Errorf("page가 아닌 타깃이 섞임: %s", p.Type)
		}
		if p.TargetID == "" {
			t.Error("타깃 식별자가 비어 있음")
		}
	}
}

func TestActivateBringsTabForward(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	page, err := s.NewPage(ctx)
	if err != nil {
		t.Fatalf("NewPage: %v", err)
	}
	defer page.Close()

	if err := page.Activate(ctx); err != nil {
		t.Errorf("Activate: %v", err)
	}
	if err := s.Activate(ctx); err != nil {
		t.Errorf("원래 탭 Activate: %v", err)
	}
}

// TestExpectPopupTimesOutCleanly는 트리거가 창을 안 열 때 구체적으로
// 알려주는지 봅니다.
func TestExpectPopupTimesOutCleanly(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	short, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	_, err := s.ExpectPopup(short, func() error {
		return nil // 아무것도 안 함
	})
	if err == nil {
		t.Fatal("창이 안 열렸는데 성공함")
	}
	if !strings.Contains(err.Error(), "새 탭이 열리지 않음") {
		t.Errorf("오류가 구체적이지 않음: %v", err)
	}
}
