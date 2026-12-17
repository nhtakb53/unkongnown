package engine

import (
	"runtime"
	"testing"
	"time"
)

// TestNoGoroutineLeakAfterClose는 세션을 닫은 뒤 goroutine이 남지
// 않는지 확인합니다. 가로채기 루프와 이벤트 구독이 살아남으면 장시간
// 도는 프로세스에서 쌓입니다.
func TestNoGoroutineLeakAfterClose(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	// 픽스처 서버는 루프 밖에서 한 번만 띄웁니다.
	//
	// 안에서 만들면 t.Cleanup이 테스트 끝에 한꺼번에 돌기 때문에 서버
	// goroutine이 반복 수만큼 쌓이고, 그것을 세션 누수로 오인하게 됩니다.
	url := newFixture(t)

	settle := func() int {
		for range 20 {
			runtime.GC()
			time.Sleep(50 * time.Millisecond)
		}
		return runtime.NumGoroutine()
	}
	before := settle()

	const rounds = 10
	for range rounds {
		s, ctx := newSessionNoCleanup(t)
		if err := s.Route(ctx, "*/api/*", func(r *Route) error { return r.Continue() }); err != nil {
			t.Fatalf("Route: %v", err)
		}
		if err := s.Navigate(ctx, url); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		page, err := s.NewPage(ctx)
		if err != nil {
			t.Fatalf("NewPage: %v", err)
		}
		_ = page.Close()
		if err := s.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	}

	after := settle()
	t.Logf("goroutine %d → %d (%d회 반복)", before, after, rounds)

	// 세션마다 하나씩 남으면 반복 수만큼 늘어납니다. 런타임 내부
	// goroutine이 오갈 수 있으므로 약간의 여유만 둡니다.
	if grew := after - before; grew >= rounds {
		buf := make([]byte, 1<<18)
		n := runtime.Stack(buf, true)
		t.Errorf("반복 %d회에 goroutine이 %d개 늘어남 — 세션당 누수로 보임\n%s",
			rounds, grew, buf[:n])
	}
}
