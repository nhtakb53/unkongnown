package engine

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/nhtakb53/unkongnown/cdp"
	"github.com/nhtakb53/unkongnown/internal/browser"
	"time"
)

// dialForVersion은 버전 조회만을 위한 짧은 CDP 연결을 엽니다.
func dialForVersion(ctx context.Context, wsURL string) (*cdp.Conn, error) {
	conn, err := cdp.Dial(ctx, wsURL)
	if err != nil {
		return nil, fmt.Errorf("engine: UA 확인용 연결: %w", err)
	}
	return conn, nil
}

// 헤드리스 Chrome은 사람이 직접 연 Chrome과 몇 가지가 다릅니다. 그 격차를
// 어떤 수단으로 메울지는 실측으로 정했습니다(zz 실험 → cdp_surface_test.go).
//
//	격차                     수단                          결과
//	UA에 HeadlessChrome      --user-agent 플래그            해결, 힌트 보존
//	                         Emulation.setUserAgentOverride 해결, 그러나 힌트 소실
//	로케일                    --lang / --accept-lang         해결
//	screen 크기               Emulation.setDeviceMetrics…    해결, 그러나 outer와 어긋남
//	window.outerWidth/Height  없음                           해결 불가
//
// 여기서 두 가지 원칙이 나옵니다.
//
// 첫째, 플래그를 Emulation보다 우선합니다. Emulation.setUserAgentOverride는
// userAgentMetadata를 함께 주지 않으면 클라이언트 힌트를 통째로 비웁니다.
// Chrome 151이라고 주장하면서 sec-ch-ua를 하나도 안 보내는 브라우저는 없으므로,
// 정합성이 오히려 나빠집니다. 그리고 about:blank는 보안 컨텍스트가 아니라
// 진짜 메타데이터를 미리 읽어둘 수도 없습니다.
//
// 둘째, 고칠 수 없는 것은 고치는 척하지 않습니다. 헤드리스는 프로브가 읽는
// 시점에 outerWidth/outerHeight가 0이고, 이는 바깥에서 메울 수 없습니다.
// 이 신호가 문제라면 답은 위장이 아니라 헤드풀 실행입니다.
//
// 이 값은 언제 읽느냐를 탑니다(실측, Chrome 151 macOS). 페이지에 인라인
// 스크립트를 심어 재면 parse와 load 시점에는 헤드리스·헤드풀 둘 다 0x0이고,
// load 다음 프레임(+16ms)부터 실제 창 크기가 들어옵니다. 그런데 우리 프로브
// 페이지를 실제로 캡처하면 헤드풀은 1200x1366을, 헤드리스는 0x0을 보고합니다.
//
// 그래서 이 항목을 Eval로 확인하면 안 됩니다. Navigate가 끝난 뒤에 읽으면
// 헤드리스도 756x556 같은 멀쩡한 값을 돌려주어 다 고쳐진 것처럼 보이는데,
// 지문 스크립트가 읽는 시점은 그보다 이릅니다. 판정은 프로브 캡처로 합니다.

// Viewport는 뷰포트와 화면 크기입니다.
//
// 지정하면 Emulation.setDeviceMetricsOverride를 겁니다. 다만 이 호출은
// inner와 screen만 덮고 outerWidth/outerHeight는 실제 창 크기로 남겨둡니다
// (실측: outer 756x556, inner 1280x800). 창보다 내용이 큰 브라우저는 없으므로
// 재정의 자체가 새 신호가 됩니다.
// 헤드풀로 도는 중이라면 이미 진짜 값이 들어 있으므로 지정하지 않는 편이 낫습니다.
type Viewport struct {
	Width  int
	Height int

	// ScreenWidth, ScreenHeight는 screen.width/height로 보고할 값입니다.
	// 0이면 Width/Height를 씁니다.
	ScreenWidth  int
	ScreenHeight int

	// DeviceScaleFactor는 devicePixelRatio입니다. 0이면 1.
	DeviceScaleFactor float64
}

func (v *Viewport) screenSize() (int, int) {
	w, h := v.ScreenWidth, v.ScreenHeight
	if w == 0 {
		w = v.Width
	}
	if h == 0 {
		h = v.Height
	}
	return w, h
}

func (v *Viewport) scale() float64 {
	if v.DeviceScaleFactor <= 0 {
		return 1
	}
	return v.DeviceScaleFactor
}

// launchArgs는 세션 설정에서 Chrome 플래그를 만듭니다.
func (o *Options) launchArgs(ctx context.Context, execPath string) ([]string, error) {
	var args []string
	if !o.NoStealthArgs {
		args = append(args, StealthArgs()...)
	}

	ua, err := o.resolveUserAgent(ctx, execPath)
	if err != nil {
		return nil, err
	}
	if ua != "" {
		args = append(args, "--user-agent="+ua)
	}

	if o.AcceptLanguage != "" {
		// --lang은 navigator.language를, --accept-lang은 헤더를 정합니다.
		// 둘을 같은 값으로 맞춰야 정합성 검사를 통과합니다.
		primary, _, _ := strings.Cut(o.AcceptLanguage, ",")
		args = append(args,
			"--lang="+primary,
			"--accept-lang="+o.AcceptLanguage,
		)
	}

	return append(args, o.ExtraArgs...), nil
}

// resolveUserAgent는 쓸 UA를 정합니다. 재정의가 필요 없으면 빈 문자열입니다.
func (o *Options) resolveUserAgent(ctx context.Context, execPath string) (string, error) {
	if o.UserAgent != "" {
		return o.UserAgent, nil
	}
	// 헤드풀 Chrome의 UA에는 애초에 헤드리스 표시가 없으므로 손댈 것이 없습니다.
	if !o.Headless || o.NoUserAgentFix {
		return "", nil
	}
	return cleanHeadlessUA(ctx, execPath)
}

// uaCache는 실행 파일 경로별로 교정된 UA를 기억합니다.
//
// UA를 알아내려면 브라우저를 한 번 띄워야 하는데(닭과 달걀), 같은 바이너리에
// 대해 매번 반복할 이유는 없습니다. Chrome이 업데이트되면 프로세스를 다시
// 시작하게 되므로 캐시가 오래 남지도 않습니다.
var uaCache sync.Map // execPath -> string

// cleanHeadlessUA는 브라우저를 잠깐 띄워 실제 UA를 알아낸 뒤,
// 헤드리스 표시만 지운 값을 돌려줍니다.
//
// 버전을 하드코딩하지 않는 이유는 Chrome 업데이트를 그대로 따라가기
// 위해서입니다. 하드코딩한 UA는 브라우저 버전과 어긋나는 순간
// 정합성 검사에 걸립니다.
func cleanHeadlessUA(ctx context.Context, execPath string) (string, error) {
	if v, ok := uaCache.Load(execPath); ok {
		return v.(string), nil
	}

	probe, err := browser.Launch(ctx, browser.Options{
		ExecPath: execPath,
		Headless: true,
	})
	if err != nil {
		return "", fmt.Errorf("engine: UA 확인용 기동: %w", err)
	}
	defer probe.Close()

	conn, err := dialForVersion(ctx, probe.WebSocketURL)
	if err != nil {
		return "", err
	}
	defer conn.Close()

	var v struct {
		UserAgent string `json:"userAgent"`
	}
	if err := conn.Call(ctx, "", "Browser.getVersion", nil, &v); err != nil {
		return "", fmt.Errorf("engine: 브라우저 버전 조회: %w", err)
	}
	if v.UserAgent == "" {
		return "", fmt.Errorf("engine: 브라우저가 UA를 돌려주지 않음")
	}

	clean := strings.Replace(v.UserAgent, "HeadlessChrome", "Chrome", 1)
	if clean == v.UserAgent {
		clean = "" // 고칠 것이 없으면 플래그를 붙이지 않습니다.
	}
	uaCache.Store(execPath, clean)
	return clean, nil
}

// SetViewport는 화면 기하를 실행 중에 바꿉니다.
//
// 반응형 화면을 검증할 때 씁니다 — 같은 페이지를 좁은 폭과 넓은 폭에서
// 각각 보는 식입니다.
//
//	s.SetViewport(ctx, engine.Viewport{Width: 390, Height: 844})
//	narrow, _ := s.IsVisible(ctx, "#모바일메뉴")
//
// 대가가 있습니다. 이 호출은 inner와 screen만 덮고 outerWidth/outerHeight는
// 실제 창 크기로 남겨둡니다. 그래서 창보다 내용이 큰, 실제 브라우저에는 없는
// 조합이 만들어집니다(실측: outer 756x556, inner 1280x800). 4층 지문에서
// 그것이 드러나므로, 지문을 재는 중이라면 쓰지 않는 편이 낫습니다.
// ClearViewport로 되돌립니다.
func (s *Session) SetViewport(ctx context.Context, vp Viewport) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if vp.Width <= 0 || vp.Height <= 0 {
		return fmt.Errorf("engine: 뷰포트 크기가 이상합니다: %dx%d", vp.Width, vp.Height)
	}
	if err := s.setViewport(ctx, &vp); err != nil {
		return err
	}

	// 페이지가 새 크기를 실제로 볼 때까지 기다립니다.
	//
	// CDP 호출은 곧바로 돌아오지만 재배치는 그 뒤에 일어납니다. 그
	// 사이에 innerWidth를 읽으면 옛 값이 나옵니다 — 느린 기계일수록
	// 그 틈이 큽니다.
	if !settleViewport(ctx, s.opts.pollInterval(), s.readViewport,
		func(w, h int) bool { return w == vp.Width && h == vp.Height }) {
		return fmt.Errorf("engine: 화면이 %dx%d로 바뀌지 않음", vp.Width, vp.Height)
	}
	return nil
}

// ClearViewport는 화면 기하 덮어쓰기를 풉니다.
//
// 실제 창 크기로 돌아갑니다. 지문을 재기 전에 되돌릴 때 씁니다.
func (s *Session) ClearViewport(ctx context.Context) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// 되돌리기 전 크기를 봐 둡니다. 되돌린 뒤 이 값에서 벗어나는 것이
	// 곧 "재배치가 끝났다"는 신호입니다. 못 읽으면 기다릴 기준이 없으니
	// 그냥 넘어갑니다.
	w0, h0, readErr := s.readViewport(ctx)

	if err := s.conn.Call(ctx, s.sessionID, "Emulation.clearDeviceMetricsOverride", nil, nil); err != nil {
		return fmt.Errorf("engine: 화면 기하 되돌리기: %w", err)
	}
	if readErr != nil {
		return nil
	}

	// 짧게만 기다립니다. 실제 창 크기가 덮어쓴 값과 우연히 같으면
	// 영영 안 바뀌는데, 그것은 잘못이 아닙니다.
	wait, cancelWait := context.WithTimeout(ctx, viewportSettleBudget)
	defer cancelWait()
	settleViewport(wait, s.opts.pollInterval(), s.readViewport,
		func(w, h int) bool { return w != w0 || h != h0 })
	return nil
}

// viewportSettleBudget은 되돌린 뒤 재배치를 기다려 줄 시간입니다.
const viewportSettleBudget = 2 * time.Second

// readViewport는 페이지가 보는 화면 크기입니다.
func (s *Session) readViewport(ctx context.Context) (w, h int, err error) {
	var v struct{ W, H int }
	if err := s.Eval(ctx, `({W: innerWidth, H: innerHeight})`, &v); err != nil {
		return 0, 0, err
	}
	return v.W, v.H, nil
}

// settleViewport는 페이지가 보는 크기가 ok를 만족할 때까지 되묻습니다.
//
// 만족하면 참, 시간이 다하면 거짓입니다. 읽기 실패는 실패로 보지 않고
// 다시 시도합니다 — 재배치 중에는 잠깐 못 읽을 수 있습니다.
//
// read를 함수로 받는 것은 브라우저 없이 재기 위해서입니다.
func settleViewport(ctx context.Context, poll time.Duration,
	read func(context.Context) (int, int, error), ok func(w, h int) bool) bool {
	for {
		if w, h, err := read(ctx); err == nil && ok(w, h) {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(poll):
		}
	}
}

// applyViewport는 기동 시 설정을 겁니다. Viewport가 nil이면 아무것도 하지
// 않습니다 — 실제 값을 덮어쓰는 것이 항상 이득은 아니기 때문입니다.
func (s *Session) applyViewport(ctx context.Context) error {
	return s.setViewport(ctx, s.opts.Viewport)
}

func (s *Session) setViewport(ctx context.Context, vp *Viewport) error {
	if vp == nil {
		return nil
	}

	sw, sh := vp.screenSize()
	params := map[string]any{
		"width":             vp.Width,
		"height":            vp.Height,
		"deviceScaleFactor": vp.scale(),
		"mobile":            false,
		"screenWidth":       sw,
		"screenHeight":      sh,
	}
	if err := s.conn.Call(ctx, s.sessionID,
		"Emulation.setDeviceMetricsOverride", params, nil); err != nil {
		return fmt.Errorf("engine: 화면 기하 설정: %w", err)
	}
	return nil
}
