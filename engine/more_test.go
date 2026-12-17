package engine

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func moreFixture(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<style>
body { margin: 0 }
#멀리 { margin-top: 3000px }
#상자 { width: 120px; height: 60px; background: #eee }
#받는곳 { width: 120px; height: 60px; background: #ddd; margin-top: 40px }
</style>
<h1 id="t">더보기</h1>
<input id="칸" value="원래값">
<div id="글">선택할 문장입니다</div>
<div id="상자" draggable="false">끌기</div>
<div id="받는곳">여기로</div>
<div id="멀리">아래쪽</div>
<div id="blur결과"></div>
<script>
document.getElementById("칸").addEventListener("blur", () => {
  document.getElementById("blur결과").textContent = "떨어짐";
});
// 마우스 이벤트로 끌기를 흉내 냅니다. 이동이 있어야 인정합니다.
(() => {
  const box = document.getElementById("상자");
  const drop = document.getElementById("받는곳");
  let dragging = false, moved = 0;
  box.addEventListener("mousedown", () => { dragging = true; moved = 0; });
  document.addEventListener("mousemove", () => { if (dragging) moved++; });
  document.addEventListener("mouseup", (e) => {
    if (!dragging) return;
    dragging = false;
    const r = drop.getBoundingClientRect();
    const inside = e.clientX >= r.left && e.clientX <= r.right &&
                   e.clientY >= r.top && e.clientY <= r.bottom;
    if (inside && moved >= 3) drop.textContent = "받음(" + moved + "회 이동)";
  });
})();
</script>`)
	})
	return newHTTPFixture(t, mux)
}

func TestFocusAndBlur(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}

	if err := s.Focus(ctx, "#칸"); err != nil {
		t.Fatalf("Focus: %v", err)
	}
	var active string
	_ = s.Eval(ctx, `document.activeElement.id`, &active)
	if active != "칸" {
		t.Errorf("초점 = %q, want 칸", active)
	}

	if err := s.Blur(ctx); err != nil {
		t.Fatalf("Blur: %v", err)
	}
	if got := mustText(t, s, ctx, "#blur결과"); got != "떨어짐" {
		t.Errorf("blur 이벤트가 안 남: %q", got)
	}
}

// TestFocusFailsOnUnfocusable은 초점을 못 받는 요소에서 조용히 넘어가지
// 않는지 봅니다. 넘어가면 다음 키가 엉뚱한 데로 갑니다.
func TestFocusFailsOnUnfocusable(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}
	// div는 tabindex가 없으면 초점을 못 받습니다.
	err := s.Focus(ctx, "#글")
	if err == nil {
		t.Fatal("초점을 못 받는 요소인데 성공함")
	}
	if !strings.Contains(err.Error(), "초점") {
		t.Errorf("오류가 원인을 안 밝힘: %v", err)
	}
}

func TestScrollTo(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}

	var before int
	_ = s.Eval(ctx, "Math.round(scrollY)", &before)
	if before != 0 {
		t.Fatalf("시작 스크롤이 %d", before)
	}
	if err := s.ScrollTo(ctx, "#멀리"); err != nil {
		t.Fatalf("ScrollTo: %v", err)
	}
	var after int
	_ = s.Eval(ctx, "Math.round(scrollY)", &after)
	if after <= before {
		t.Errorf("스크롤이 안 움직임: %d → %d", before, after)
	}

	// 화면 안에 들어왔는지도 봅니다. 스크롤만 하고 안 보이면 소용없습니다.
	visible, err := s.IsVisible(ctx, "#멀리")
	if err != nil || !visible {
		t.Errorf("스크롤 후에도 안 보임 (err=%v)", err)
	}
}

// TestDragToMovesWhilePressed는 누른 채로 실제 이동이 일어나는지 봅니다.
//
// 누르고 바로 떼면 목록 정렬 같은 것이 대개 동작하지 않습니다.
// 라이브러리들이 드래그 중인지 판단할 때 이동 이벤트를 보기 때문입니다.
func TestDragToMovesWhilePressed(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}

	if err := s.DragTo(ctx, "#상자", "#받는곳"); err != nil {
		t.Fatalf("DragTo: %v", err)
	}
	got := mustText(t, s, ctx, "#받는곳")
	if !strings.HasPrefix(got, "받음(") {
		t.Errorf("놓기가 인정 안 됨: %q", got)
	}
	t.Logf("결과: %s", got)
}

func TestSelectText(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}

	got, err := s.SelectText(ctx, "#글")
	if err != nil {
		t.Fatalf("SelectText: %v", err)
	}
	if !strings.Contains(got, "선택할 문장") {
		t.Errorf("선택된 글 = %q", got)
	}
	var sel string
	_ = s.Eval(ctx, `getSelection().toString()`, &sel)
	if !strings.Contains(sel, "선택할 문장") {
		t.Errorf("브라우저 선택이 안 됨: %q", sel)
	}

	// 입력 칸은 다른 경로를 탑니다.
	val, err := s.SelectText(ctx, "#칸")
	if err != nil {
		t.Fatalf("입력 칸 SelectText: %v", err)
	}
	if val != "원래값" {
		t.Errorf("입력 칸 선택 = %q", val)
	}
}

func TestPDF(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("대기: %v", err)
	}

	pdf, err := s.PDF(ctx)
	if err != nil {
		t.Fatalf("PDF: %v", err)
	}
	if !strings.HasPrefix(string(pdf), "%PDF-") {
		t.Errorf("PDF 서명이 아님: %.20q", pdf)
	}
	if len(pdf) < 1000 {
		t.Errorf("PDF가 너무 작음: %d바이트", len(pdf))
	}
	t.Logf("PDF %d바이트", len(pdf))
}

// TestMissingSelectorFailsClearly는 없는 셀렉터에서 무엇이 없는지
// 알려주는지 봅니다.
//
// 여기서 도는 것은 각 함수 앞의 WaitFor/WaitReady입니다. 함수 안쪽의
// "missing" 분기는 WaitFor 뒤에 요소가 사라지는 경우를 위한 방어라,
// 확정적으로 만들 수 없어 이 시험이 덮지 못합니다.
func TestMissingSelectorFailsClearly(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, moreFixture(t)); err != nil {
		t.Fatalf("이동: %v", err)
	}

	short, cancel := shortContext(ctx, 1500_000_000)
	defer cancel()

	for name, call := range map[string]func() error{
		"Focus":      func() error { return s.Focus(short, "#없음") },
		"ScrollTo":   func() error { return s.ScrollTo(short, "#없음") },
		"SelectText": func() error { _, err := s.SelectText(short, "#없음"); return err },
		"DragTo":     func() error { return s.DragTo(short, "#없음", "#받는곳") },
	} {
		err := call()
		if err == nil {
			t.Errorf("%s: 없는 셀렉터인데 성공함", name)
			continue
		}
		if !strings.Contains(err.Error(), "없음") {
			t.Errorf("%s: 어느 셀렉터인지 안 밝힘: %v", name, err)
		}
	}
}
