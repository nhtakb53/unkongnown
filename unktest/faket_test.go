package unktest

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// fakeT는 실패를 흉내 내는 TestingT입니다.
//
// 증거 저장은 t.Failed()가 참일 때만 돕니다. 진짜 하위 테스트를 실패시켜
// 그 경로를 타게 하면 실패가 부모로 전파되어 우리 테스트가 빨갛게 됩니다.
// 그래서 실패한 척할 수 있는 T가 필요합니다.
type fakeT struct {
	name string

	mu       sync.Mutex
	failed   bool
	skipped  bool
	logs     []string
	cleanups []func()
}

func (f *fakeT) Helper()      {}
func (f *fakeT) Name() string { return f.name }

func (f *fakeT) Failed() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.failed
}

func (f *fakeT) Log(args ...any) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.logs = append(f.logs, fmt.Sprint(args...))
}

// Fatalf는 진짜 testing.T처럼 현재 고루틴을 끝냅니다.
// 기록만 하고 넘어가면 뒤 코드가 nil을 만져 엉뚱한 곳에서 터집니다.
func (f *fakeT) Fatalf(format string, args ...any) {
	f.mu.Lock()
	f.failed = true
	f.logs = append(f.logs, fmt.Sprintf(format, args...))
	f.mu.Unlock()
	runtime.Goexit()
}

func (f *fakeT) Skip(args ...any) {
	f.mu.Lock()
	f.skipped = true
	f.logs = append(f.logs, fmt.Sprint(args...))
	f.mu.Unlock()
	runtime.Goexit()
}

func (f *fakeT) Skipf(format string, args ...any) {
	f.Skip(fmt.Sprintf(format, args...))
}

func (f *fakeT) Cleanup(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cleanups = append(f.cleanups, fn)
}

// Fail은 실패를 표시합니다. 증거 저장을 유도할 때 씁니다.
func (f *fakeT) Fail() {
	f.mu.Lock()
	f.failed = true
	f.mu.Unlock()
}

// runCleanups는 testing과 같이 등록의 역순으로 정리를 돌립니다.
func (f *fakeT) runCleanups() {
	f.mu.Lock()
	fns := append([]func(){}, f.cleanups...)
	f.cleanups = nil
	f.mu.Unlock()

	for i := len(fns) - 1; i >= 0; i-- {
		fns[i]()
	}
}

func (f *fakeT) output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.logs, "\n")
}

// runFake는 fakeT 위에서 본문을 돌리고 정리까지 마칩니다.
//
// 본문을 고루틴에서 도는 이유는 Fatalf/Skip이 runtime.Goexit을 부르기
// 때문입니다. 호출한 고루틴만 끝나야 하지 테스트 전체가 끝나면 안 됩니다.
func runFake(t *testing.T, name string, body func(*fakeT)) *fakeT {
	t.Helper()

	f := &fakeT{name: name}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		defer f.runCleanups()
		body(f)
	}()
	wg.Wait()

	if f.skipped {
		t.Skipf("가짜 T가 건너뜀: %s", f.output())
	}
	return f
}

// TestFakeTRunsCleanupsInReverse는 가짜 T 자체가 맞게 도는지 봅니다.
// 이게 틀리면 아래 테스트들이 전부 거짓 통과합니다.
func TestFakeTRunsCleanupsInReverse(t *testing.T) {
	var order []string
	f := &fakeT{name: "x"}
	f.Cleanup(func() { order = append(order, "첫째") })
	f.Cleanup(func() { order = append(order, "둘째") })
	f.runCleanups()

	if got := strings.Join(order, ","); got != "둘째,첫째" {
		t.Errorf("정리 순서 = %q, want 둘째,첫째", got)
	}
}

// TestFakeTFatalfStopsBody는 Fatalf 뒤 코드가 안 도는지 봅니다.
func TestFakeTFatalfStopsBody(t *testing.T) {
	reached := false
	f := runFake(t, "x", func(f *fakeT) {
		f.Fatalf("여기서 멈춰야 함")
		reached = true
	})
	if reached {
		t.Error("Fatalf 뒤 코드가 실행됨")
	}
	if !f.Failed() {
		t.Error("Fatalf인데 Failed()가 거짓")
	}
}
