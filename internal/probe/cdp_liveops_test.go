package probe

import (
	"context"
	"testing"

	"github.com/nhtakb53/unkongnown/cdp"
)

// 표면 실측(cdp_surface_test.go)은 모든 조작을 페이지 로드 *전에* 했습니다.
// 하지만 Engine B는 페이지가 살아있는 동안 계속 CDP를 호출합니다.
//
// 여기서는 페이지가 뜬 뒤의 조작이 인스펙터를 켜는지 봅니다. 프로브 표현식을
// 페이지 안에서 직접 평가해 그때그때 상태를 다시 잽니다.

// TestLiveEvaluateStaysQuiet은 페이지 로드 후 Runtime.evaluate를 반복해도
// 3층 프로브가 조용한지 확인합니다.
//
// Engine B는 클릭 한 번, 값 하나 읽을 때마다 이 호출을 씁니다. 여기서
// 인스펙터가 켜진다면 우회 경로 전체가 무너집니다.
func TestLiveEvaluateStaysQuiet(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	s := driveSession(t, "라이브 evaluate", nil)

	// 페이지 로드 시점에는 깨끗해야 합니다(음성 대조와 동일).
	if fired := firedProbes(s.Capture); len(fired) > 0 {
		t.Fatalf("로드 시점에 이미 발동함: %v", fired)
	}

	// 자동화가 할 법한 일을 반복합니다.
	for i := range 20 {
		if got := s.evalBool(t, "document.readyState === 'complete'", 0); !got && i == 0 {
			t.Log("문서가 아직 완료 상태가 아님 (무시하고 계속)")
		}
		s.evalBool(t, "!!document.querySelector('body')", 0)
	}

	// 그 뒤에 다시 재봅니다.
	if s.evalBool(t, probeExpression, 0) {
		t.Error("Runtime.evaluate를 반복한 뒤 프로브가 발동함 — " +
			"evaluate가 인스펙터를 켠다는 뜻이며 우회 경로가 무효화됨")
		return
	}
	t.Log("evaluate 40회 후에도 3층 프로브 조용함")
}

// TestLiveIsolatedWorldStaysQuiet은 격리 세계에서 평가해도 조용한지 봅니다.
//
// 격리 세계는 페이지의 JS와 전역을 공유하지 않으므로, 우리가 주입한 코드가
// 페이지에서 보이지 않는다는 장점이 있습니다. 다만 그 대가로 CDP 상태가
// 달라진다면 의미가 없습니다.
func TestLiveIsolatedWorldStaysQuiet(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	s := driveSession(t, "라이브 격리 세계", nil)
	if fired := firedProbes(s.Capture); len(fired) > 0 {
		t.Fatalf("로드 시점에 이미 발동함: %v", fired)
	}

	frameID, err := mainFrameID(s.Ctx, s.Conn, s.ID)
	if err != nil {
		t.Fatalf("Page.getFrameTree: %v", err)
	}

	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := s.Conn.Call(s.Ctx, s.ID, "Page.createIsolatedWorld", map[string]any{
		"frameId":   frameID,
		"worldName": "unkongnown",
	}, &world); err != nil {
		t.Fatalf("Page.createIsolatedWorld: %v", err)
	}
	if world.ExecutionContextID == 0 {
		t.Fatal("격리 세계 컨텍스트 ID가 0")
	}
	t.Logf("격리 세계 컨텍스트 ID: %d", world.ExecutionContextID)

	// 격리 세계에서 몇 번 평가합니다.
	for range 10 {
		s.evalBool(t, "typeof document === 'object'", world.ExecutionContextID)
	}

	// 격리 세계에서 잰 프로브.
	if s.evalBool(t, probeExpression, world.ExecutionContextID) {
		t.Error("격리 세계에서 프로브가 발동함")
	}
	// 페이지의 주 컨텍스트에서 잰 프로브. 실제 안티봇이 도는 곳입니다.
	if s.evalBool(t, probeExpression, 0) {
		t.Error("격리 세계 사용 후 주 컨텍스트에서 프로브가 발동함")
		return
	}
	t.Log("격리 세계 사용 후에도 주 컨텍스트의 3층 프로브 조용함")
}

// TestLiveIsolatedWorldIsInvisible은 격리 세계에 주입한 값이 페이지의 주
// 컨텍스트에서 보이지 않는지 확인합니다.
//
// 2층(전역 스캔) 방어의 근거입니다. Playwright가 __pwInitScripts 같은
// 전역을 남기는 것이 바로 이 격리를 쓰지 않아서 생기는 문제입니다.
func TestLiveIsolatedWorldIsInvisible(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	s := driveSession(t, "격리 세계 가시성", nil)

	frameID, err := mainFrameID(s.Ctx, s.Conn, s.ID)
	if err != nil {
		t.Fatalf("Page.getFrameTree: %v", err)
	}
	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	if err := s.Conn.Call(s.Ctx, s.ID, "Page.createIsolatedWorld", map[string]any{
		"frameId": frameID, "worldName": "unkongnown",
	}, &world); err != nil {
		t.Fatalf("Page.createIsolatedWorld: %v", err)
	}

	// 격리 세계에 흔적을 남깁니다.
	s.evalBool(t, "globalThis.__wk_secret = 1; true", world.ExecutionContextID)

	// 격리 세계에서는 보여야 합니다.
	if !s.evalBool(t, "typeof globalThis.__wk_secret !== 'undefined'", world.ExecutionContextID) {
		t.Error("격리 세계에 남긴 값이 그 안에서도 안 보임")
	}
	// 주 컨텍스트에서는 안 보여야 합니다.
	if s.evalBool(t, "typeof globalThis.__wk_secret !== 'undefined'", 0) {
		t.Error("격리 세계에 남긴 값이 페이지에서 보임 — 격리가 동작하지 않음")
		return
	}
	t.Log("격리 세계의 전역이 페이지에서 보이지 않음")
}

// TestLiveDomainEnablesStayQuiet은 자동화에 필요한 도메인들을 페이지가 살아있는
// 동안 켰을 때도 조용한지 확인합니다.
func TestLiveDomainEnablesStayQuiet(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	s := driveSession(t, "라이브 도메인 활성화", nil)

	for _, domain := range []string{"Page", "DOM", "Network", "Log"} {
		if err := s.Conn.Call(s.Ctx, s.ID, domain+".enable", nil, nil); err != nil {
			t.Fatalf("%s.enable: %v", domain, err)
		}
		if s.evalBool(t, probeExpression, 0) {
			t.Errorf("%s.enable 이후 3층 프로브가 발동함", domain)
			return
		}
		t.Logf("%-8s enable 후 조용함", domain)
	}
}

// TestLiveRuntimeEnableIsDetected는 살아있는 페이지에서 Runtime.enable을
// 켰을 때 즉시 탐지되는지 확인합니다.
//
// 위의 "조용함" 검사들이 프로브가 죽어서 조용한 게 아님을 보증하는
// 양성 대조입니다.
func TestLiveRuntimeEnableIsDetected(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	s := driveSession(t, "라이브 Runtime.enable", nil)

	if s.evalBool(t, probeExpression, 0) {
		t.Fatal("Runtime.enable 전에 이미 발동함")
	}

	if err := s.Conn.Call(s.Ctx, s.ID, "Runtime.enable", nil, nil); err != nil {
		t.Fatalf("Runtime.enable: %v", err)
	}

	if !s.evalBool(t, probeExpression, 0) {
		t.Error("살아있는 페이지에서 Runtime.enable을 켰는데 프로브가 발동하지 않음")
		return
	}
	t.Log("Runtime.enable을 켠 즉시 3층 프로브 발동 — 프로브가 살아 있음이 확인됨")
}

// enableAll은 여러 도메인을 한 번에 켜는 setup을 만듭니다.
func enableAll(domains ...string) setupFunc {
	return func(ctx context.Context, conn *cdp.Conn, s string) error {
		for _, d := range domains {
			if err := conn.Call(ctx, s, d+".enable", nil, nil); err != nil {
				return err
			}
		}
		return nil
	}
}

// TestFullAutomationStackStaysQuiet은 Engine B가 실제로 쓸 조합을 전부 켜고
// 페이지를 열어도 조용한지 확인합니다. 이 조합이 안전 표면의 정의입니다.
func TestFullAutomationStackStaysQuiet(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	c := drive(t, "전체 자동화 스택", enableAll("Page", "DOM", "Network", "Log"))
	if fired := firedProbes(c); len(fired) > 0 {
		t.Errorf("자동화 스택 전체를 켰더니 발동함: %v", fired)
		return
	}
	t.Logf("Page + DOM + Network + Log 전부 켠 상태로도 3층 프로브 조용함 (프로브 %d개 수집)",
		len(c.JS.Probes))
}
