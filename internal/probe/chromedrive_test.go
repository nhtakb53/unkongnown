package probe

import (
	"context"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/cdp"
	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

// 이 파일은 실제 Chrome을 CDP로 몰아 프로브 페이지를 열고 결과를 회수하는
// 테스트 헬퍼입니다. 3층 계측을 실측으로 검증하는 모든 테스트가 이걸 씁니다.

// setupFunc는 페이지를 로드하기 *전에* 실행할 CDP 조작입니다.
// 여기서 무엇을 하느냐가 실험의 독립 변수입니다.
type setupFunc func(ctx context.Context, conn *cdp.Conn, sessionID string) error

// session은 페이지 로드 후에도 계속 조작할 수 있는 CDP 세션입니다.
// 로드 이후의 동작이 프로브를 발동시키는지 보려면 이게 필요합니다.
type session struct {
	Capture *Capture
	Conn    *cdp.Conn
	ID      string
	Ctx     context.Context
}

// drive는 프로브 페이지를 열어 캡처만 돌려주는 간편 버전입니다.
func drive(t *testing.T, label string, setup setupFunc) *Capture {
	t.Helper()
	return driveSession(t, label, setup).Capture
}

// driveSession은 Chrome을 기동하고 CDP로 붙어, setup을 실행한 뒤 프로브
// 페이지를 열고, 캡처와 함께 살아있는 세션을 돌려줍니다.
//
// 순서가 핵심입니다. setup은 반드시 Page.navigate *이전*에 실행됩니다.
// 페이지의 JS가 돌 때 이미 그 상태여야 프로브가 관측할 수 있습니다.
func driveSession(t *testing.T, label string, setup setupFunc) *session {
	t.Helper()

	exe, err := browser.FindExecutable()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	pageURL, col := startProbeServer(t, label)

	// 반환된 session을 호출자가 계속 쓰므로 defer로 취소하면 안 됩니다.
	// 테스트가 끝날 때 정리되도록 t.Cleanup에 겁니다.
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	// 자체 서명 인증서를 받아들여야 하므로 IgnoreCertErrors를 켭니다.
	chrome, err := browser.Launch(ctx, browser.Options{
		ExecPath:         exe,
		Headless:         true,
		IgnoreCertErrors: true,
		StartupTimeout:   30 * time.Second,
	})
	if err != nil {
		t.Fatalf("Chrome 기동: %v", err)
	}
	t.Cleanup(func() { _ = chrome.Close() })

	conn, err := cdp.Dial(ctx, chrome.WebSocketURL)
	if err != nil {
		t.Fatalf("CDP 연결: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	sessionID := attachToNewPage(t, ctx, conn)

	if setup != nil {
		if err := setup(ctx, conn, sessionID); err != nil {
			t.Fatalf("setup: %v", err)
		}
	}

	if err := conn.Call(ctx, sessionID, "Page.navigate",
		map[string]any{"url": pageURL}, nil); err != nil {
		t.Fatalf("Page.navigate: %v", err)
	}

	capture, err := col.WaitTimeout(45 * time.Second)
	if err != nil {
		t.Fatalf("캡처를 받지 못함: %v", err)
	}
	if capture.JS == nil {
		t.Fatal("JS 결과가 없음")
	}
	return &session{Capture: capture, Conn: conn, ID: sessionID, Ctx: ctx}
}

// probeExpression은 3층 프로브를 페이지 안에서 직접 실행해 결과를 돌려주는
// 표현식입니다. 페이지 로드 이후의 임의 시점에 CDP 상태를 다시 재는 데 씁니다.
//
// probe.html의 cdp.prepare_stack_trace와 같은 기법입니다. Chrome 151까지는
// 프로토타입 체인 Proxy(ownKeys 트랩)를 썼으나 152(V8 15.2)에서 막혔습니다.
// 두 곳이 같은 기법을 써야 "페이지 로드 시점"과 "그 뒤"의 측정이 같은 자를 씁니다.
const probeExpression = `(() => {
  let fired = false;
  const err = new Error();
  const prev = Object.getOwnPropertyDescriptor(Error, "prepareStackTrace");
  Error.prepareStackTrace = () => { fired = true; return ""; };
  try { console.groupEnd(err); } finally {
    if (prev) Object.defineProperty(Error, "prepareStackTrace", prev);
    else delete Error.prepareStackTrace;
  }
  return fired;
})()`

// evalBool은 페이지에서 표현식을 평가해 불리언 결과를 돌려줍니다.
// contextID가 0이면 기본 컨텍스트에서 평가합니다.
func (s *session) evalBool(t *testing.T, expr string, contextID int) bool {
	t.Helper()

	params := map[string]any{"expression": expr, "returnByValue": true}
	if contextID != 0 {
		params["contextId"] = contextID
	}

	var res struct {
		Result struct {
			Value any `json:"value"`
		} `json:"result"`
		ExceptionDetails map[string]any `json:"exceptionDetails"`
	}
	if err := s.Conn.Call(s.Ctx, s.ID, "Runtime.evaluate", params, &res); err != nil {
		t.Fatalf("Runtime.evaluate: %v", err)
	}
	if res.ExceptionDetails != nil {
		t.Fatalf("평가 중 예외: %v", res.ExceptionDetails)
	}
	b, ok := res.Result.Value.(bool)
	if !ok {
		t.Fatalf("불리언이 아닌 결과: %#v", res.Result.Value)
	}
	return b
}

// startProbeServer는 임의 포트로 계측 서버를 띄우고 URL과 수집기를 돌려줍니다.
func startProbeServer(t *testing.T, label string) (string, *Collector) {
	t.Helper()

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}

	col := &Collector{Label: label, RequireJS: true}
	srv := &Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          col.Handler(),
		HandshakeTimeout: 15 * time.Second,
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	return "https://127.0.0.1:" + portOf(t, srv) + "/", col
}

// attachToNewPage는 빈 페이지 타깃을 만들고 붙어 세션 ID를 돌려줍니다.
//
// flatten:true는 세션을 같은 WebSocket 위에 다중화하는 현대적 방식입니다.
// 이 호출들 자체는 Runtime 도메인을 건드리지 않습니다.
func attachToNewPage(t *testing.T, ctx context.Context, conn *cdp.Conn) string {
	t.Helper()

	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := conn.Call(ctx, "", "Target.createTarget",
		map[string]any{"url": "about:blank"}, &created); err != nil {
		t.Fatalf("Target.createTarget: %v", err)
	}

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := conn.Call(ctx, "", "Target.attachToTarget",
		map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		t.Fatalf("Target.attachToTarget: %v", err)
	}
	return attached.SessionID
}

func portOf(t *testing.T, s *Server) string {
	t.Helper()
	addr := s.BoundAddr().String()
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[i+1:]
		}
	}
	t.Fatalf("주소에서 포트를 찾을 수 없음: %s", addr)
	return ""
}

// cdpProbes는 3층 프로브의 이름들입니다. 죽은 기법도 함께 둡니다 —
// "하나라도 발동"이 판정이고, 어느 것이 살아 있는지가 로그에 남습니다.
var cdpProbes = []string{"cdp.error_stack_getter", "cdp.proto_proxy_trap", "cdp.prepare_stack_trace"}

// firedProbes는 캡처에서 발동한 3층 프로브 이름을 돌려줍니다.
func firedProbes(c *Capture) []string {
	var out []string
	for _, name := range cdpProbes {
		if c.JS.Probes[name] == true {
			out = append(out, name)
		}
	}
	return out
}

// mainFrameID는 페이지의 최상위 프레임 ID를 알아냅니다.
// Page.enable 없이도 동작하는지 자체가 실험 대상입니다.
func mainFrameID(ctx context.Context, conn *cdp.Conn, session string) (string, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := conn.Call(ctx, session, "Page.getFrameTree", nil, &tree); err != nil {
		return "", err
	}
	return tree.FrameTree.Frame.ID, nil
}
