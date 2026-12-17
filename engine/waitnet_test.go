package engine

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"
)

// TestWaitForNetworkIdleWaitsForLateXHR은 로드 이벤트 뒤에 오는 요청을
// 기다리는지 봅니다.
//
// 요즘 페이지는 로드 뒤에도 계속 요청합니다. 목록을 XHR로 채우고
// 이미지를 뒤늦게 넣습니다.
//
// idle은 그 요청이 시작되기까지의 간격보다 커야 합니다. 정적 대기는
// 임계값보다 긴 침묵 뒤에 오는 것을 못 기다립니다 — 끝난 것과 구분할
// 방법이 없기 때문입니다.
func TestWaitForNetworkIdleWaitsForLateXHR(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">늦은 요청</h1>
<div id="out">아직</div>
<script>
// 로드가 끝난 한참 뒤에 채웁니다.
setTimeout(async () => {
  const r = await fetch("/late");
  document.getElementById("out").textContent = await r.text();
}, 200);
</script>`)
	})
	mux.HandleFunc("/late", func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(300 * time.Millisecond)
		fmt.Fprint(w, "채워짐")
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	// 로드 직후에는 아직 비어 있어야 합니다.
	if got := mustText(t, s, ctx, "#out"); got != "아직" {
		t.Logf("로드 직후 이미 채워짐: %q (경쟁이므로 오류는 아님)", got)
	}

	// 200ms 뒤에 시작하므로 임계값을 그보다 넉넉히 잡습니다.
	if err := s.WaitForNetworkIdle(ctx, 600*time.Millisecond); err != nil {
		t.Fatalf("WaitForNetworkIdle: %v", err)
	}
	if got := mustText(t, s, ctx, "#out"); got != "채워짐" {
		t.Errorf("조용해진 뒤 = %q, want 채워짐 — 늦은 요청을 안 기다렸습니다", got)
	}
}

// TestWaitForNetworkIdleReturnsQuicklyWhenQuiet은 이미 조용하면 바로
// 돌아오는지 봅니다. 매번 고정 시간을 자면 스위트가 느려집니다.
func TestWaitForNetworkIdleReturnsQuicklyWhenQuiet(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">조용함</h1>`)
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("대기: %v", err)
	}

	const idle = 250 * time.Millisecond
	start := time.Now()
	if err := s.WaitForNetworkIdle(ctx, idle); err != nil {
		t.Fatalf("WaitForNetworkIdle: %v", err)
	}
	took := time.Since(start)
	t.Logf("조용한 페이지에서 %v", took)

	// idle 한 번 정도면 충분합니다. 몇 배씩 걸리면 무언가 잘못된 것입니다.
	if took > idle*4 {
		t.Errorf("이미 조용한데 %v 걸림 (idle %v)", took, idle)
	}
}

// TestWaitForNetworkIdleGivesUpOnEndlessTraffic은 끝없이 요청하는
// 페이지에서 오류를 내는지 봅니다. 조용해질 리 없는 곳에 무한정
// 매달리면 스위트가 멈춥니다.
func TestWaitForNetworkIdleGivesUpOnEndlessTraffic(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">폴링</h1>
<script>setInterval(() => fetch("/poll").catch(() => {}), 80);</script>`)
	})
	mux.HandleFunc("/poll", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, "ok")
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	// 세션 시간 제한(20초)보다 짧게 잡아 이 시험이 오래 안 걸리게 합니다.
	short, cancel := shortContext(ctx, 3*time.Second)
	defer cancel()

	err := s.WaitForNetworkIdle(short, 400*time.Millisecond)
	if err == nil {
		t.Error("끝없이 요청하는데 조용해졌다고 함")
	}
}

// shortContext는 더 짧은 마감을 붙입니다.
func shortContext(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, d)
}

// TestWaitForNetworkIdleWaitsForInflight는 시작만 되고 안 끝난 요청을
// 조용한 것으로 보지 않는지 봅니다.
//
// 이벤트가 멈춘 것과 요청이 끝난 것은 다릅니다. 느린 서버에 요청 하나를
// 걸어 두면 그 뒤로 이벤트가 없는데, 그것을 조용하다고 하면 응답이
// 오기도 전에 화면을 찍게 됩니다.
func TestWaitForNetworkIdleWaitsForInflight(t *testing.T) {
	s, ctx := newSession(t)

	release := make(chan struct{})
	t.Cleanup(func() {
		select {
		case <-release:
		default:
			close(release)
		}
	})

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">느린 요청</h1>
<div id="out">아직</div>
<script>
fetch("/slow").then(r => r.text()).then(v => {
  document.getElementById("out").textContent = v;
});
</script>`)
	})
	mux.HandleFunc("/slow", func(w http.ResponseWriter, r *http.Request) {
		// 풀어 줄 때까지 붙잡습니다. 그동안 네트워크 이벤트는 없습니다.
		select {
		case <-release:
		case <-r.Context().Done():
			return
		}
		fmt.Fprint(w, "끝남")
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("대기: %v", err)
	}

	// 요청이 떠 있는 동안은 조용하다고 하면 안 됩니다.
	early, cancelEarly := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancelEarly()
	if err := s.WaitForNetworkIdle(early, 300*time.Millisecond); err == nil {
		t.Error("요청이 떠 있는데 조용하다고 함")
	}

	// 풀어 주면 조용해져야 합니다.
	close(release)
	if err := s.WaitForNetworkIdle(ctx, 300*time.Millisecond); err != nil {
		t.Fatalf("풀어 준 뒤에도 안 조용해짐: %v", err)
	}
	if got := mustText(t, s, ctx, "#out"); got != "끝남" {
		t.Errorf("결과 = %q", got)
	}
}

// TestWaitForNetworkIdleHandlesRedirects는 리다이렉트가 있어도 요청 수가
// 맞는지 봅니다.
//
// 리다이렉트는 같은 요청 번호로 requestWillBeSent가 다시 오는데 완료는
// 한 번만 옵니다. 단순 카운터로 세면 수가 영영 안 줄어 조용해지지
// 않습니다. 실제로 로그인 흐름(303)에서 이것 때문에 멈췄습니다.
func TestWaitForNetworkIdleHandlesRedirects(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/start", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/mid", http.StatusSeeOther)
	})
	mux.HandleFunc("/mid", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/end", http.StatusFound)
	})
	mux.HandleFunc("/end", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">끝</h1>`)
	})
	url := newHTTPFixture(t, mux)

	if err := s.Navigate(ctx, url+"/start"); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		t.Fatalf("대기: %v", err)
	}

	short, cancel := shortContext(ctx, 3*time.Second)
	defer cancel()
	if err := s.WaitForNetworkIdle(short, 300*time.Millisecond); err != nil {
		t.Fatalf("리다이렉트 뒤 조용해지지 않음: %v", err)
	}

	// XHR 리다이렉트도 마찬가지입니다.
	var ignored any
	if err := s.Eval(ctx, `fetch("/start").then(r => r.text())`, &ignored); err != nil {
		t.Fatalf("fetch: %v", err)
	}
	short2, cancel2 := shortContext(ctx, 3*time.Second)
	defer cancel2()
	if err := s.WaitForNetworkIdle(short2, 300*time.Millisecond); err != nil {
		t.Fatalf("XHR 리다이렉트 뒤 조용해지지 않음: %v", err)
	}
}
