package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// histFixture는 서로 링크된 세 페이지입니다.
func histFixture(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	for _, p := range []string{"a", "b", "c"} {
		name := p
		mux.HandleFunc("/"+name, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			fmt.Fprintf(w, `<h1 id="p">%s</h1><a id="next" href="/b">다음</a>`, name)
		})
	}
	mux.HandleFunc("/count", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		// 요청마다 값이 달라집니다. 캐시를 썼는지 볼 때 씁니다.
		w.Header().Set("Cache-Control", "max-age=3600")
		fmt.Fprintf(w, `<h1 id="p">%d</h1>`, time.Now().UnixNano())
	})
	return newHTTPFixture(t, mux)
}

func TestBackAndForward(t *testing.T) {
	s, ctx := newSession(t)
	url := histFixture(t)

	if err := s.Navigate(ctx, url+"/a"); err != nil {
		t.Fatalf("a: %v", err)
	}
	if err := s.Navigate(ctx, url+"/b"); err != nil {
		t.Fatalf("b: %v", err)
	}
	if err := s.Navigate(ctx, url+"/c"); err != nil {
		t.Fatalf("c: %v", err)
	}

	if err := s.Back(ctx); err != nil {
		t.Fatalf("Back: %v", err)
	}
	if got := mustText(t, s, ctx, "#p"); got != "b" {
		t.Errorf("뒤로 간 뒤 = %q, want b", got)
	}
	if err := s.Back(ctx); err != nil {
		t.Fatalf("Back: %v", err)
	}
	if got := mustText(t, s, ctx, "#p"); got != "a" {
		t.Errorf("두 번 뒤로 = %q, want a", got)
	}
	if err := s.Forward(ctx); err != nil {
		t.Fatalf("Forward: %v", err)
	}
	if got := mustText(t, s, ctx, "#p"); got != "b" {
		t.Errorf("앞으로 = %q, want b", got)
	}
}

// TestBackAtStartFailsLoudly는 갈 곳이 없을 때 조용히 넘어가지 않는지
// 봅니다. 조용히 넘어가면 다음 검증이 엉뚱한 페이지를 봅니다.
func TestBackAtStartFailsLoudly(t *testing.T) {
	s, ctx := newSession(t)
	url := histFixture(t)

	if err := s.Navigate(ctx, url+"/a"); err != nil {
		t.Fatalf("a: %v", err)
	}
	// about:blank 다음이 첫 페이지이므로 한 번은 뒤로 갈 수 있습니다.
	// 두 번째는 갈 곳이 없어야 합니다.
	_ = s.Back(ctx)
	err := s.Back(ctx)
	if err == nil {
		t.Fatal("갈 곳이 없는데 오류가 없음")
	}
	if !errors.Is(err, ErrNoHistory) {
		t.Errorf("오류 = %v, want ErrNoHistory로 구분 가능", err)
	}
}

func TestCanGoBackAndForward(t *testing.T) {
	s, ctx := newSession(t)
	url := histFixture(t)

	if err := s.Navigate(ctx, url+"/a"); err != nil {
		t.Fatalf("a: %v", err)
	}
	if err := s.Navigate(ctx, url+"/b"); err != nil {
		t.Fatalf("b: %v", err)
	}

	back, err := s.CanGoBack(ctx)
	if err != nil {
		t.Fatalf("CanGoBack: %v", err)
	}
	if !back {
		t.Error("뒤로 갈 곳이 있는데 없다고 함")
	}
	fwd, err := s.CanGoForward(ctx)
	if err != nil {
		t.Fatalf("CanGoForward: %v", err)
	}
	if fwd {
		t.Error("앞으로 갈 곳이 없는데 있다고 함")
	}

	if err := s.Back(ctx); err != nil {
		t.Fatalf("Back: %v", err)
	}
	if fwd, _ := s.CanGoForward(ctx); !fwd {
		t.Error("뒤로 간 뒤엔 앞으로 갈 곳이 있어야 함")
	}
}

// TestReloadHardBypassesCache는 캐시 무시가 실제로 서버를 다시 부르는지
// 봅니다.
//
// 내용을 비교하는 것으로는 부족합니다. 소프트 새로고침도 값이 달라질 수
// 있어서 둘을 구분하지 못합니다. 서버가 실제로 몇 번 불렸는지를 세야
// 합니다 — ignoreCache가 하는 일이 그것이기 때문입니다.
func TestReloadHardBypassesCache(t *testing.T) {
	s, ctx := newSession(t)

	var mu sync.Mutex
	hits := map[string]int{}
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="p">문서</h1><img src="/img.png">`)
	})
	mux.HandleFunc("/img.png", func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits["img"]++
		mu.Unlock()
		// 오래 캐시하라고 말합니다. 소프트 새로고침은 이걸 존중합니다.
		w.Header().Set("Cache-Control", "max-age=3600")
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(onePixelPNG)
	})
	url := newHTTPFixture(t, mux)

	load := func() { _ = s.WaitFor(ctx, "#p"); _ = s.WaitForNetworkIdle(ctx, 400*time.Millisecond) }

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	load()

	mu.Lock()
	afterFirst := hits["img"]
	mu.Unlock()
	if afterFirst != 1 {
		t.Fatalf("첫 로드에서 이미지 요청 %d회", afterFirst)
	}

	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	load()
	mu.Lock()
	afterSoft := hits["img"]
	mu.Unlock()

	if err := s.ReloadHard(ctx); err != nil {
		t.Fatalf("ReloadHard: %v", err)
	}
	load()
	mu.Lock()
	afterHard := hits["img"]
	mu.Unlock()

	t.Logf("이미지 요청: 첫 로드 %d · 소프트 후 %d · 하드 후 %d",
		afterFirst, afterSoft, afterHard)

	if afterHard <= afterSoft {
		t.Errorf("ReloadHard가 캐시를 다시 안 물음 (소프트 후 %d, 하드 후 %d)",
			afterSoft, afterHard)
	}
}

// TestReloadKeepsURL은 새로고침이 주소를 바꾸지 않는지 봅니다.
func TestReloadKeepsURL(t *testing.T) {
	s, ctx := newSession(t)
	url := histFixture(t)

	if err := s.Navigate(ctx, url+"/b"); err != nil {
		t.Fatalf("이동: %v", err)
	}
	before, _ := s.URL(ctx)
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	after, _ := s.URL(ctx)
	if before != after {
		t.Errorf("주소가 바뀜: %s → %s", before, after)
	}
	if !strings.HasSuffix(after, "/b") {
		t.Errorf("주소 = %s", after)
	}
}

func mustText(t *testing.T, s *Session, ctx context.Context, sel string) string {
	t.Helper()
	if err := s.WaitFor(ctx, sel); err != nil {
		t.Fatalf("%s 대기: %v", sel, err)
	}
	got, err := s.Text(ctx, sel)
	if err != nil {
		t.Fatalf("%s 읽기: %v", sel, err)
	}
	return strings.TrimSpace(got)
}

// newHTTPFixture는 평문 HTTP 픽스처를 띄웁니다.
func newHTTPFixture(t *testing.T, h http.Handler) string {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv.URL
}
