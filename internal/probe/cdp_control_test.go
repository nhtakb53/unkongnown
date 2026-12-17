package probe

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/cdp"
	"github.com/nhtakb53/unkongnown/internal/browser"
)

// 3층(CDP 프로토콜 지문) 프로브의 대조 실험입니다.
//
// 같은 브라우저로 같은 페이지를 두 번 엽니다. 차이는 단 하나 —
// 페이지를 로드하기 전에 Runtime.enable을 호출했는가입니다.
//
//	음성 대조: Runtime.enable 없음 → 프로브가 false여야 함
//	양성 대조: Runtime.enable 있음 → 프로브가 true여야 함
//
// 이 한 쌍이 없으면 프로브가 "탐지 안 됨"을 뜻하는지 "고장남"을 뜻하는지
// 구분할 수 없습니다. 항상 false만 내는 프로브는 계측이 아닙니다.

// TestCDPProbeNegativeControl은 Runtime.enable 없이 몰았을 때 프로브가
// 조용한지 확인합니다. 여기서 참이 나오면 거짓 양성이며, 프로브가
// CDP가 아닌 다른 것에 반응하고 있다는 뜻입니다.
func TestCDPProbeNegativeControl(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	c := drive(t, "cdp 음성 대조", nil)
	if fired := firedProbes(c); len(fired) > 0 {
		t.Errorf("Runtime.enable을 켜지 않았는데 발동함: %v", fired)
	}
	t.Logf("음성 대조 통과 — 프로브 %d개 수집", len(c.JS.Probes))
}

// TestCDPProbePositiveControl은 Runtime.enable을 켜고 몰았을 때 프로브가
// 실제로 발동하는지 확인합니다.
//
// 기법마다 수명이 다릅니다. error_stack_getter는 2025년 5월 V8 패치로,
// proto_proxy_trap은 Chrome 152(V8 15.2)에서 막혔고, prepare_stack_trace가
// 현재 유효한 기법입니다. 그래서 "셋 중 최소 하나"를 요구합니다.
func TestCDPProbePositiveControl(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	c := drive(t, "cdp 양성 대조", func(ctx context.Context, conn *cdp.Conn, s string) error {
		return conn.Call(ctx, s, "Runtime.enable", nil, nil)
	})

	for _, name := range cdpProbes {
		t.Logf("%-26s %v", name, c.JS.Probes[name])
	}

	fired := firedProbes(c)
	if len(fired) == 0 {
		t.Errorf("Runtime.enable을 켰는데 3층 프로브가 하나도 발동하지 않음 — "+
			"프로브가 동작하지 않거나 V8이 부작용을 없앴을 수 있음 (%v)", cdpProbes)
		return
	}
	t.Logf("양성 대조 통과 — 발동한 프로브: %v", fired)
}

// TestCDPClientRejectsClosedConn은 연결이 닫힌 뒤의 호출이 조용히 매달리지
// 않고 오류를 내는지 확인합니다.
func TestCDPClientRejectsClosedConn(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	chrome, err := browser.Launch(ctx, browser.Options{Headless: true, StartupTimeout: 30 * time.Second})
	if err != nil {
		t.Fatalf("Chrome 기동: %v", err)
	}
	defer chrome.Close()

	conn, err := cdp.Dial(ctx, chrome.WebSocketURL)
	if err != nil {
		t.Fatalf("CDP 연결: %v", err)
	}

	var version struct {
		Product string `json:"product"`
	}
	if err := conn.Call(ctx, "", "Browser.getVersion", nil, &version); err != nil {
		t.Fatalf("Browser.getVersion: %v", err)
	}
	if version.Product == "" {
		t.Error("제품 문자열이 비어 있음")
	}
	t.Logf("브라우저: %s", version.Product)

	_ = conn.Close()

	err = conn.Call(ctx, "", "Browser.getVersion", nil, &version)
	if err == nil {
		t.Error("닫힌 연결에서 호출이 성공함")
	}
	if errors.Is(err, context.DeadlineExceeded) {
		t.Error("닫힌 연결에서 매달렸다가 타임아웃됨 — 즉시 오류를 내야 함")
	}
}
