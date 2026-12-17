package probe

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/nhtakb53/unkongnown/cdp"
)

// 어떤 CDP 조작이 3층 프로브를 발동시키는지 실측합니다.
//
// Engine B가 쓸 수 있는 "안전한 표면"을 정의하기 위한 실험입니다. 추측으로
// 정하면 안 됩니다 — 도메인 하나만 잘못 켜도 판정이 갈리는 층이 열립니다.
//
// 각 사례는 프로브 페이지를 로드하기 *전에* 해당 조작을 하고, 페이지의 JS가
// 돌 때 프로브가 발동하는지 봅니다.

// surfaceCase는 실험 한 건입니다.
type surfaceCase struct {
	name string
	// want는 프로브가 발동해야 하는지 여부입니다.
	// 아직 모르는 항목은 wantUnknown으로 두고 결과를 기록만 합니다.
	want        bool
	wantUnknown bool
	setup       setupFunc
}

func simpleEnable(domain string) setupFunc {
	return func(ctx context.Context, conn *cdp.Conn, s string) error {
		return conn.Call(ctx, s, domain+".enable", nil, nil)
	}
}

func TestCDPSurfaceMatrix(t *testing.T) {
	if testing.Short() {
		t.Skip("사례마다 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}

	cases := []surfaceCase{
		{
			name: "baseline_attach_only",
			want: false,
		},
		{
			// Runtime 도메인이 문제의 근원임을 재확인합니다.
			name:  "runtime_enable",
			want:  true,
			setup: simpleEnable("Runtime"),
		},
		{
			// 페이지 생애주기 이벤트. 자동화에 사실상 필수입니다.
			name:        "page_enable",
			wantUnknown: true,
			setup:       simpleEnable("Page"),
		},
		{
			name:        "dom_enable",
			wantUnknown: true,
			setup:       simpleEnable("DOM"),
		},
		{
			name:        "network_enable",
			wantUnknown: true,
			setup:       simpleEnable("Network"),
		},
		{
			// Log와 Console은 콘솔 메시지를 다루므로 Runtime과 같은 경로를
			// 탈 가능성이 있습니다.
			name:        "log_enable",
			wantUnknown: true,
			setup:       simpleEnable("Log"),
		},
		{
			name:        "console_enable",
			wantUnknown: true,
			setup:       simpleEnable("Console"),
		},
		{
			// Runtime.enable 없이 곧바로 평가할 수 있는지.
			// 오류가 나면 그것도 결과입니다.
			name:        "runtime_evaluate_without_enable",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				var res map[string]any
				err := conn.Call(ctx, s, "Runtime.evaluate",
					map[string]any{"expression": "1+1", "returnByValue": true}, &res)
				if err != nil {
					t.Logf("  Runtime.evaluate 오류: %v", err)
					return nil // 오류 자체가 관측 결과이므로 실험은 계속합니다.
				}
				t.Logf("  Runtime.evaluate 성공: %v", res)
				return nil
			},
		},
		{
			// 격리 세계는 executionContextId를 직접 돌려줍니다.
			// Runtime 이벤트 없이 컨텍스트를 확보하는 유력한 우회 경로입니다.
			name:        "page_create_isolated_world",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				frameID, err := mainFrameID(ctx, conn, s)
				if err != nil {
					t.Logf("  Page.getFrameTree 오류: %v", err)
					return nil
				}
				var world struct {
					ExecutionContextID int `json:"executionContextId"`
				}
				err = conn.Call(ctx, s, "Page.createIsolatedWorld", map[string]any{
					"frameId":   frameID,
					"worldName": "unkongnown",
				}, &world)
				if err != nil {
					t.Logf("  Page.createIsolatedWorld 오류: %v", err)
					return nil
				}
				t.Logf("  격리 세계 컨텍스트 ID: %d", world.ExecutionContextID)
				return nil
			},
		},
		{
			// 모든 문서 로드 시 스크립트를 주입하는 경로.
			// worldName을 주면 격리 세계에서 실행됩니다.
			name:        "add_script_on_new_document",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, s, "Page.addScriptToEvaluateOnNewDocument",
					map[string]any{
						"source":    "globalThis.__wk_marker = 1;",
						"worldName": "unkongnown",
					}, nil)
			},
		},
		{
			// UA와 로케일을 바로잡는 데 필요합니다. 헤드리스 Chrome은 UA에
			// HeadlessChrome을 넣고 로케일도 기준선과 다릅니다.
			name:        "emulation_set_user_agent_override",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, s, "Emulation.setUserAgentOverride", map[string]any{
					"userAgent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
						"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/151.0.0.0 Safari/537.36",
					"acceptLanguage": "ko,en-US,en",
					"platform":       "MacIntel",
				}, nil)
			},
		},
		{
			// 화면 기하를 바로잡는 데 필요합니다.
			name:        "emulation_set_device_metrics_override",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, s, "Emulation.setDeviceMetricsOverride", map[string]any{
					"width": 1280, "height": 800,
					"deviceScaleFactor": 2, "mobile": false,
					"screenWidth": 2560, "screenHeight": 1440,
				}, nil)
			},
		},
		{
			// 스크린샷. 실패 화면을 남기려면 필요합니다.
			name:        "page_capture_screenshot",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				var res struct {
					Data string `json:"data"`
				}
				if err := conn.Call(ctx, s, "Page.captureScreenshot",
					map[string]any{"format": "png"}, &res); err != nil {
					t.Logf("  Page.captureScreenshot 오류: %v", err)
					return nil
				}
				t.Logf("  스크린샷 %d바이트(base64)", len(res.Data))
				return nil
			},
		},
		{
			// 네트워크 가로채기.
			//
			// Fetch.enable은 모든 요청을 멈춰 세우고 클라이언트가 재개시키기를
			// 기다립니다. requestPaused를 처리하지 않으면 Page.navigate조차
			// 반환되지 않습니다 — 실제로 그렇게 90초 만에 타임아웃했습니다.
			// 스텔스 문제가 아니라, 이 도메인을 켜려면 반드시 이벤트 루프를
			// 함께 돌려야 한다는 뜻입니다.
			name:        "fetch_enable_with_handler",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				events, cancel := conn.Subscribe("Fetch.requestPaused")
				go func() {
					defer cancel()
					for {
						select {
						case ev, ok := <-events:
							if !ok {
								return
							}
							var p struct {
								RequestID string `json:"requestId"`
							}
							if json.Unmarshal(ev.Params, &p) != nil {
								continue
							}
							_ = conn.Call(context.Background(), ev.SessionID,
								"Fetch.continueRequest",
								map[string]any{"requestId": p.RequestID}, nil)
						case <-conn.Done():
							return
						}
					}
				}()
				return conn.Call(ctx, s, "Fetch.enable", nil, nil)
			},
		},
		{
			// 팝업·새 탭에 자동으로 붙습니다. 새 창이 열리는 흐름
			// (SSO 로그인 등)을 다루려면 필요합니다.
			name:        "target_set_auto_attach",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, s, "Target.setAutoAttach", map[string]any{
					"autoAttach": true, "waitForDebuggerOnStart": false, "flatten": true,
				}, nil)
			},
		},
		{
			name:        "target_set_discover_targets",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, "", "Target.setDiscoverTargets",
					map[string]any{"discover": true}, nil)
			},
		},
		{
			// 다운로드 경로 지정. 파일을 받는 흐름을 테스트하려면 필요합니다.
			name:        "browser_set_download_behavior",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, "", "Browser.setDownloadBehavior", map[string]any{
					"behavior":      "allow",
					"downloadPath":  t.TempDir(),
					"eventsEnabled": true,
				}, nil)
			},
		},
		{
			name:        "emulation_set_timezone_override",
			wantUnknown: true,
			setup: func(ctx context.Context, conn *cdp.Conn, s string) error {
				return conn.Call(ctx, s, "Emulation.setTimezoneOverride",
					map[string]any{"timezoneId": "Asia/Seoul"}, nil)
			},
		},
	}

	type outcome struct {
		name  string
		fired []string
	}
	var results []outcome

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			c := drive(t, "surface/"+tc.name, tc.setup)
			fired := firedProbes(c)
			results = append(results, outcome{tc.name, fired})

			if tc.wantUnknown {
				t.Logf("관측: 발동=%v", fired)
				return
			}
			if got := len(fired) > 0; got != tc.want {
				t.Errorf("발동=%v, want %v (발동한 프로브: %v)", got, tc.want, fired)
			}
		})
	}

	// 표로 정리해 남깁니다. 이 표가 Engine B의 설계 제약이 됩니다.
	t.Log("")
	t.Log("=== CDP 표면 실측 결과 ===")
	t.Logf("%-34s %s", "조작", "3층 프로브")
	for _, r := range results {
		verdict := "안전"
		if len(r.fired) > 0 {
			verdict = "발동 " + joinNames(r.fired)
		}
		t.Logf("%-34s %s", r.name, verdict)
	}
}

func joinNames(ns []string) string {
	out := ""
	for i, n := range ns {
		if i > 0 {
			out += ", "
		}
		out += n
	}
	return out
}
