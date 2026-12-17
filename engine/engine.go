// Package engine은 실제 Chrome을 CDP로 직접 모는 브라우저 세션입니다.
//
// # 설계 불변식
//
// Runtime.enable을 절대 호출하지 않습니다. 이 호출 하나가 V8 인스펙터의
// console 인자 직렬화를 켜고, 그 부작용은 페이지의 JS에서 관측 가능합니다
// (프로토타입 체인 Proxy의 ownKeys 트랩). 3층 탐지의 근원이며, 판정이
// 실제로 갈리는 지점입니다.
//
// 규칙을 주석으로만 두면 언젠가 어기게 되므로, 연결 수준에서 금지합니다
// (cdp.Conn.Forbid). 어떤 코드 경로도 이 메서드를 부를 수 없습니다.
//
// # 어떻게 JS를 실행하는가
//
// 정상 경로는 Runtime.enable → executionContextCreated 이벤트로 컨텍스트를
// 발견 → Runtime.evaluate 입니다. 첫 단계를 쓸 수 없으므로 두 가지를 씁니다.
//
//   - Runtime.evaluate는 Runtime.enable 없이도 동작합니다 (실측 확인).
//   - Page.createIsolatedWorld는 executionContextId를 직접 돌려줍니다.
//
// 평가는 격리 세계에서 합니다. 격리 세계는 페이지와 DOM은 공유하지만 JS
// 전역은 공유하지 않으므로, 우리가 만든 변수가 페이지에 보이지 않습니다.
// Playwright가 __pwInitScripts 같은 전역을 노출하는 것이 바로 이 격리를
// 쓰지 않아서 생기는 문제입니다(2층).
package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/nhtakb53/unkongnown/cdp"
	"github.com/nhtakb53/unkongnown/internal/browser"
)

// worldName은 격리 세계의 이름입니다.
//
// 이 이름은 CDP 프로토콜 안에만 존재하며 페이지의 JS에서는 조회할 수
// 없습니다. 그래도 도구 이름을 그대로 쓰지는 않습니다.
const worldName = "__wk"

// forbidReason은 Runtime.enable을 막는 이유입니다. 오류 메시지에 실립니다.
const forbidReason = "Runtime.enable은 V8 인스펙터의 직렬화 부작용을 켜서 " +
	"페이지 JS에서 탐지 가능해집니다 (3층). 격리 세계 + Runtime.evaluate를 쓰세요."

// stealthArgs는 엔진이 기본으로 붙이는 Chrome 플래그입니다.
//
// 플래그는 최소로 유지하는 것이 원칙입니다(플래그 조합 자체가 지문이므로).
// 여기 있는 것은 실측으로 필요성과 안전성이 확인된 것만입니다.
//
// --disable-blink-features=AutomationControlled
//
//	CDP를 붙이면 Chrome이 navigator.webdriver를 true로 보고합니다. 헤드리스
//	여부와 무관하며, CDP 부착 자체가 원인입니다(실측). 이 플래그는 그 동작을
//	Blink 레벨에서 끕니다.
//
//	JS로 덮어쓰는 흔한 방법과 다릅니다. JS 셰임은 속성 서술자가
//	js-getter로 바뀌어 그 자체로 탐지되지만, 이 플래그를 쓰면 서술자가
//	native-getter로 유지되어 진짜 Chrome과 구분되지 않습니다.
var stealthArgs = []string{
	"--disable-blink-features=AutomationControlled",
}

// StealthArgs는 엔진이 기본으로 붙이는 플래그 목록을 돌려줍니다.
// 무엇이 왜 붙는지 확인할 수 있도록 노출합니다.
func StealthArgs() []string {
	out := make([]string, len(stealthArgs))
	copy(out, stealthArgs)
	return out
}

// Options는 세션 설정입니다.
type Options struct {
	// Headless가 참이면 화면 없이 띄웁니다.
	Headless bool

	// ExecPath가 비어 있으면 설치된 Chrome을 찾습니다.
	ExecPath string

	// UserDataDir가 비어 있으면 임시 프로필을 만들고 Close에서 지웁니다.
	//
	// 매번 새 프로필은 재현성에는 좋지만, 방문 기록도 저장소도 완전히
	// 빈 브라우저가 됩니다(실측: localStorage 0, IndexedDB 0, 권한 전부
	// prompt). 매번 처음인 방문자는 그 자체로 눈에 띕니다.
	//
	// 흔적을 쌓으려면 browser.ProfilePath로 이름 붙은 경로를 받아 넘깁니다.
	UserDataDir string

	// ProfileName을 지정하면 그 이름의 지속 프로필을 씁니다.
	// UserDataDir를 함께 주면 UserDataDir가 이깁니다.
	//
	// 사람 흉내 매개변수인 Profile과는 다른 것입니다. 이쪽은 브라우저의
	// 사용자 데이터 디렉터리입니다.
	ProfileName string

	// IgnoreCertErrors는 자체 서명 인증서를 받아들입니다.
	// 로컬 계측 서버에 붙을 때만 씁니다.
	IgnoreCertErrors bool

	// ExtraArgs는 Chrome 추가 플래그입니다. 지문에 영향을 주므로 신중히.
	ExtraArgs []string

	// NoStealthArgs가 참이면 기본 스텔스 플래그(StealthArgs)를 붙이지
	// 않습니다. 대조 실험용이며, 평소에는 켜 두어야 합니다.
	NoStealthArgs bool

	// UserAgent를 지정하면 --user-agent 플래그로 넘깁니다.
	//
	// 비워두면 헤드리스일 때만 자동 보정합니다 — 실제 UA를 읽어 헤드리스
	// 표시만 지웁니다. 버전을 하드코딩하지 않으므로 Chrome 업데이트를
	// 그대로 따라갑니다. 헤드풀에는 애초에 그 표시가 없어 손대지 않습니다.
	UserAgent string

	// NoUserAgentFix가 참이면 헤드리스 UA 자동 보정을 하지 않습니다.
	// 대조 실험용입니다.
	NoUserAgentFix bool

	// AcceptLanguage는 --lang과 --accept-lang으로 넘겨 Accept-Language
	// 헤더와 navigator.languages를 함께 정합니다 (예: "ko,en-US,en").
	// 비우면 시스템 로케일을 따릅니다.
	AcceptLanguage string

	// Viewport를 지정하면 화면 기하를 재정의합니다. nil이면 손대지 않습니다.
	//
	// 주의: 이 재정의는 inner와 screen만 덮고 outerWidth/outerHeight는 실제
	// 창 크기로 남겨둡니다. 창보다 내용이 큰, 실제 브라우저에는 없는 조합이
	// 됩니다(실측: outer 756x556, inner 1280x800).
	// 헤드풀이면 이미 진짜 값이 들어 있으므로 지정하지 않는 편이 낫습니다.
	Viewport *Viewport

	// NoHumanize가 참이면 입력을 즉시 보냅니다.
	//
	// 기본은 사람 같은 타이밍과 궤적을 씁니다. 이 라이브러리의 목적이
	// 그것이기 때문입니다. 끄면 훨씬 빠르지만, 4층 계측에서 즉시
	// 드러납니다 (측정 결과 21개 지표 중 19개가 사람 범위 밖).
	NoHumanize bool

	// Profile은 사람 같은 입력의 타이밍 분포입니다.
	// 비워두면 DefaultProfile을 씁니다.
	Profile *HumanProfile

	// Seed는 타이밍·궤적 난수의 시드입니다.
	//
	// 0이면 매 세션 달라집니다. 값을 주면 같은 조작이 같은 타이밍으로
	// 재현되므로, 랜덤화를 쓰면서도 테스트를 결정적으로 유지할 수 있습니다.
	Seed int64

	// Timeout은 동작 하나에 허용할 기본 시간입니다. 0이면 30초.
	Timeout time.Duration

	// PollInterval은 조작 가능 상태를 다시 확인하는 간격입니다. 0이면 50ms.
	PollInterval time.Duration
}

func (o *Options) timeout() time.Duration {
	if o.Timeout > 0 {
		return o.Timeout
	}
	return 30 * time.Second
}

func (o *Options) pollInterval() time.Duration {
	if o.PollInterval > 0 {
		return o.PollInterval
	}
	return 50 * time.Millisecond
}

// sessionKind는 세션의 소유 범위입니다.
//
// 셋을 구분해야 Close가 옳게 동작합니다. 프레임은 탭을 공유하므로 아무것도
// 닫으면 안 되고, 팝업은 자기 탭만 닫아야 하며, 최초 세션만 브라우저를
// 종료할 수 있습니다.
type sessionKind int

const (
	kindRoot  sessionKind = iota // 브라우저를 소유. Close가 전부 정리
	kindFrame                    // iframe 파생. Close는 아무것도 안 함
	kindPage                     // 별도 탭. Close는 그 탭만 닫음
)

// Session은 브라우저 탭 하나를 조종하는 세션입니다.
type Session struct {
	opts Options

	chrome *browser.Chrome
	conn   *cdp.Conn

	targetID  string
	sessionID string

	human *humanizer // NoHumanize면 nil

	// frameID가 비어 있으면 최상위 프레임입니다. Frame()으로 파생된
	// 세션은 여기에 대상 프레임을 담습니다.
	frameID string

	// frameOffset은 이 프레임이 페이지 안에서 놓인 위치입니다.
	//
	// 프레임 안에서 잰 좌표는 그 프레임 기준인데 마우스 이벤트는 페이지
	// 전체 좌표를 받으므로, 그만큼 더해야 엉뚱한 곳을 누르지 않습니다.
	// 파생 세션에서만 0이 아닙니다.
	//
	// 조작 직전마다 다시 재므로 mu로 보호합니다. 같은 프레임 세션을
	// 여러 goroutine에서 쓰면 그 갱신과 읽기가 겹칩니다.
	frameOffset Point

	// kind는 이 세션이 무엇인지, 따라서 Close가 무엇을 닫아야 하는지입니다.
	kind sessionKind

	// parent와 frameSel은 조작 직전에 프레임 위치를 다시 재기 위한
	// 정보입니다. 페이지가 스크롤되면 iframe이 움직이기 때문입니다.
	parent   *Session
	frameSel string

	// 도메인은 필요해질 때만 켭니다. 켜지 않은 도메인은 탐지 표면이
	// 아니라는 원칙입니다.
	domOnce    sync.Once
	domErr     error
	attachOnce sync.Once

	// inflight는 진행 중인 요청 수를 셉니다. WaitForNetworkIdle이 씁니다.
	inflight  *inflightTracker
	attachErr error

	// downloadDir는 Browser.setDownloadBehavior로 정한 경로입니다.
	downloadDir string

	// 네트워크 가로채기 상태.
	routeMu   sync.Mutex
	routes    []routeRule
	routeStop func()

	mu      sync.Mutex
	worldID int // 0이면 아직 없거나 무효화됨

	// 커서의 마지막 위치. 다음 이동이 여기서 출발해야 궤적이 이어집니다.
	cursor Point
}

// Open은 Chrome을 기동하고 빈 탭에 붙은 세션을 돌려줍니다.
func Open(ctx context.Context, opts Options) (*Session, error) {
	exe := opts.ExecPath
	if exe == "" {
		found, err := browser.FindExecutable()
		if err != nil {
			return nil, err
		}
		exe = found
	}

	// UA 교정처럼 실제 브라우저에 물어봐야 아는 값이 있어서, 플래그는
	// 기동 직전에 조립합니다.
	args, err := opts.launchArgs(ctx, exe)
	if err != nil {
		return nil, err
	}

	userDir := opts.UserDataDir
	if userDir == "" && opts.ProfileName != "" {
		userDir, err = browser.ProfilePath(opts.ProfileName)
		if err != nil {
			return nil, err
		}
	}

	chrome, err := browser.Launch(ctx, browser.Options{
		ExecPath:         exe,
		UserDataDir:      userDir,
		Headless:         opts.Headless,
		IgnoreCertErrors: opts.IgnoreCertErrors,
		ExtraArgs:        args,
	})
	if err != nil {
		return nil, err
	}

	s := &Session{opts: opts, chrome: chrome}
	if !opts.NoHumanize {
		profile := DefaultProfile()
		if opts.Profile != nil {
			profile = *opts.Profile
		}
		s.human = newHumanizer(profile, opts.Seed)
	}

	conn, err := cdp.Dial(ctx, chrome.WebSocketURL)
	if err != nil {
		_ = chrome.Close()
		return nil, err
	}
	s.conn = conn

	// 불변식을 여기서 구조로 못 박습니다.
	conn.Forbid(forbidReason, "Runtime.enable", "Console.enable")

	if err := s.attach(ctx); err != nil {
		_ = s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Session) attach(ctx context.Context) error {
	var created struct {
		TargetID string `json:"targetId"`
	}
	if err := s.conn.Call(ctx, "", "Target.createTarget",
		map[string]any{"url": "about:blank"}, &created); err != nil {
		return fmt.Errorf("engine: 탭 생성: %w", err)
	}
	s.targetID = created.TargetID

	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := s.conn.Call(ctx, "", "Target.attachToTarget",
		map[string]any{"targetId": created.TargetID, "flatten": true}, &attached); err != nil {
		return fmt.Errorf("engine: 탭에 붙기: %w", err)
	}
	s.sessionID = attached.SessionID

	// Page는 로드 완료 이벤트에 필요하며, 3층 프로브에 걸리지 않는 것이
	// 실측으로 확인되었습니다.
	if err := s.conn.Call(ctx, s.sessionID, "Page.enable", nil, nil); err != nil {
		return fmt.Errorf("engine: Page.enable: %w", err)
	}

	// 요청 수 세기는 붙는 시점부터 시작해야 합니다. 나중에 시작하면
	// 이미 떠 있던 요청을 못 봅니다.
	if err := s.startInflightTracker(ctx); err != nil {
		return err
	}

	// 아직 about:blank이므로, 첫 내비게이션 전에 겁니다.
	return s.applyViewport(ctx)
}

// Close는 세션과 브라우저를 정리합니다.
//
// 무엇을 닫는지는 세션 종류에 달려 있습니다.
//
//	최초 세션  연결과 브라우저를 모두 종료
//	팝업·새 탭 그 탭만 닫음. 브라우저는 살아 있음
//	프레임     아무것도 하지 않음. 탭을 공유하기 때문
func (s *Session) Close() error {
	switch s.kind {
	case kindFrame:
		// 프레임은 탭을 공유하므로 추적기도 공유합니다. 여기서 멈추면
		// 부모 세션의 대기가 망가집니다.
		return nil

	case kindPage:
		s.stopInflightTracker()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := s.conn.Call(ctx, "", "Target.closeTarget",
			map[string]any{"targetId": s.targetID}, nil); err != nil {
			return fmt.Errorf("engine: 탭 닫기: %w", err)
		}
		return s.waitTargetGone(ctx)
	}

	// 가로채기 루프를 먼저 세웁니다. 연결이 끊긴 뒤에 남아 있으면
	// 의미가 없습니다.
	s.routeMu.Lock()
	stop := s.routeStop
	s.routeStop = nil
	s.routes = nil
	s.routeMu.Unlock()
	if stop != nil {
		stop()
	}

	// 연결을 닫기 전에 멈춰야 합니다. 닫은 뒤에는 구독 채널이 이미
	// 끊겨 대기가 영영 안 풀립니다.
	s.stopInflightTracker()

	var first error
	if s.conn != nil {
		if err := s.conn.Close(); err != nil {
			first = err
		}
	}
	if s.chrome != nil {
		if err := s.chrome.Close(); err != nil && first == nil {
			first = err
		}
	}
	return first
}

// waitTargetGone은 탭이 실제로 사라질 때까지 기다립니다.
//
// Target.closeTarget은 비동기입니다. 반환됐다고 탭이 없어진 것이 아니라,
// 곧바로 목록을 세면 아직 남아 있습니다. Close가 돌아왔으면 닫혀 있어야
// 호출자가 그 다음 동작을 안심하고 이어갈 수 있습니다.
func (s *Session) waitTargetGone(ctx context.Context) error {
	for {
		var res struct {
			TargetInfos []struct {
				TargetID string `json:"targetId"`
			} `json:"targetInfos"`
		}
		if err := s.conn.Call(ctx, "", "Target.getTargets", nil, &res); err != nil {
			// 연결이 끊겼다면 탭도 남아 있을 수 없습니다.
			return nil
		}

		found := false
		for _, t := range res.TargetInfos {
			if t.TargetID == s.targetID {
				found = true
				break
			}
		}
		if !found {
			return nil
		}

		select {
		case <-ctx.Done():
			return fmt.Errorf("engine: 탭이 닫히지 않음: %w", ctx.Err())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Conn은 하위 CDP 연결을 노출합니다.
// 엔진이 감싸지 않은 기능이 필요할 때 쓰되, 금지 목록은 그대로 적용됩니다.
func (s *Session) Conn() *cdp.Conn { return s.conn }

// SessionID는 붙어 있는 타깃의 세션 ID입니다.
func (s *Session) SessionID() string { return s.sessionID }

// --- 내비게이션 ---

// navigateAttempts는 이동을 걸어 볼 최대 횟수입니다.
const navigateAttempts = 3

// navigateRetryDelay는 다시 걸기 전에 두는 틈입니다.
const navigateRetryDelay = 150 * time.Millisecond

// isRetryableNavError는 다시 걸면 되는 이동 오류인지 봅니다.
//
// # ERR_CERT_VERIFIER_CHANGED
//
// 이것은 실패가 아니라 "지금 것을 다시 걸라"는 뜻입니다. Chrome이 뜬
// 직후 인증서 검증기 설정이 갱신되면, 그 순간 진행 중이던 요청은
// 예전 설정으로 판단하던 것이라 버려집니다. 인증서가 나쁘다는 말이
// 아닙니다.
//
// 리눅스 러너에서 기동 1~2초 안의 첫 이동이 이것으로 죽었습니다.
// macOS에서는 부하를 걸고 20회 반복해도 나오지 않았습니다 — 기계가
// 느릴수록 갱신과 첫 이동이 겹칠 확률이 커집니다.
//
// 진짜 인증서 문제는 여기서 걸러집니다. ERR_CERT_AUTHORITY_INVALID
// 같은 것은 다시 걸어도 같은 답이 오므로 재시도가 시간만 버립니다.
//
// 변수인 것은 시험에서 바꿔 끼우기 위해서입니다. 이 오류는 우리가
// 마음대로 일으킬 수 없어서, 재시도 경로 자체를 재려면 다른 오류를
// 재시도 대상으로 바꿔 끼워야 합니다.
var isRetryableNavError = func(errorText string) bool {
	return strings.Contains(errorText, "ERR_CERT_VERIFIER_CHANGED")
}

// Navigate는 URL로 이동하고 load 이벤트까지 기다립니다.
func (s *Session) Navigate(ctx context.Context, url string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// navigate를 호출하기 *전에* 구독해야 이벤트를 놓치지 않습니다.
	events, unsubscribe := s.conn.Subscribe("Page.loadEventFired")
	defer unsubscribe()

	var res struct {
		FrameID   string `json:"frameId"`
		ErrorText string `json:"errorText"`
	}
	for attempt := 1; ; attempt++ {
		res.ErrorText = ""
		if err := s.conn.Call(ctx, s.sessionID, "Page.navigate",
			map[string]any{"url": url}, &res); err != nil {
			return fmt.Errorf("engine: %s 이동: %w", url, err)
		}
		if res.ErrorText == "" {
			break
		}
		if attempt >= navigateAttempts || !isRetryableNavError(res.ErrorText) {
			return fmt.Errorf("engine: %s 이동 실패: %s", url, res.ErrorText)
		}

		// 곧바로 다시 걸면 같은 이유로 또 버려집니다. 설정이 자리잡을
		// 짧은 틈을 줍니다.
		select {
		case <-ctx.Done():
			return fmt.Errorf("engine: %s 이동 재시도 대기: %w", url, ctx.Err())
		case <-time.After(navigateRetryDelay):
		}
	}

	// 문서가 바뀌었으므로 격리 세계는 사라졌습니다.
	s.invalidateWorld()

	select {
	case <-events:
		return nil
	case <-s.conn.Done():
		return errors.New("engine: 이동 중 연결이 끊김")
	case <-ctx.Done():
		return fmt.Errorf("engine: %s 로드 대기: %w", url, ctx.Err())
	}
}

// URL은 현재 페이지 주소입니다.
func (s *Session) URL(ctx context.Context) (string, error) {
	var out string
	err := s.Eval(ctx, "location.href", &out)
	return out, err
}

// Title은 현재 문서 제목입니다.
func (s *Session) Title(ctx context.Context) (string, error) {
	var out string
	err := s.Eval(ctx, "document.title", &out)
	return out, err
}

// --- 평가 ---

// Eval은 격리 세계에서 표현식을 평가하고 결과를 out으로 언마샬합니다.
// out이 nil이면 결과를 버립니다. 프라미스는 자동으로 기다립니다.
func (s *Session) Eval(ctx context.Context, expression string, out any) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()
	return s.evalRetry(ctx, expression, out)
}

// Call은 함수 소스를 인자와 함께 격리 세계에서 호출합니다.
//
// 인자는 JSON으로 직렬화해 표현식에 심으므로, 사용자 입력이 코드로
// 해석되는 일이 없습니다.
func (s *Session) Call(ctx context.Context, fnSource string, args []any, out any) error {
	expr, err := buildCall(fnSource, args)
	if err != nil {
		return err
	}
	return s.Eval(ctx, expr, out)
}

func buildCall(fnSource string, args []any) (string, error) {
	parts := make([]string, len(args))
	for i, a := range args {
		b, err := json.Marshal(a)
		if err != nil {
			return "", fmt.Errorf("engine: 인자 %d 직렬화: %w", i, err)
		}
		parts[i] = string(b)
	}
	return "(" + fnSource + ")(" + strings.Join(parts, ",") + ")", nil
}

// evalRetry는 컨텍스트가 무효화된 경우 격리 세계를 다시 만들고 한 번 재시도합니다.
//
// 우리가 시작하지 않은 내비게이션(리다이렉트, 페이지 내 링크)으로도 격리
// 세계는 사라집니다. 그때마다 호출자가 신경 쓰지 않도록 여기서 흡수합니다.
func (s *Session) evalRetry(ctx context.Context, expression string, out any) error {
	err := s.evalOnce(ctx, expression, out)
	if err == nil || !isStaleContext(err) {
		return err
	}
	s.invalidateWorld()
	return s.evalOnce(ctx, expression, out)
}

func (s *Session) evalOnce(ctx context.Context, expression string, out any) error {
	worldID, err := s.ensureWorld(ctx)
	if err != nil {
		return err
	}

	var res struct {
		Result struct {
			Value json.RawMessage `json:"value"`
		} `json:"result"`
		ExceptionDetails *struct {
			Text      string `json:"text"`
			Exception *struct {
				Description string `json:"description"`
			} `json:"exception"`
		} `json:"exceptionDetails"`
	}

	err = s.conn.Call(ctx, s.sessionID, "Runtime.evaluate", map[string]any{
		"expression":    expression,
		"contextId":     worldID,
		"returnByValue": true,
		"awaitPromise":  true,
	}, &res)
	if err != nil {
		return err
	}

	if d := res.ExceptionDetails; d != nil {
		msg := d.Text
		if d.Exception != nil && d.Exception.Description != "" {
			msg = d.Exception.Description
		}
		return fmt.Errorf("engine: 페이지에서 예외 발생: %s", msg)
	}

	if out == nil || len(res.Result.Value) == 0 {
		return nil
	}
	if err := json.Unmarshal(res.Result.Value, out); err != nil {
		return fmt.Errorf("engine: 결과 파싱: %w", err)
	}
	return nil
}

// isStaleContext는 격리 세계가 사라져서 난 오류인지 판단합니다.
func isStaleContext(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	return strings.Contains(msg, "Cannot find context") ||
		strings.Contains(msg, "Execution context was destroyed") ||
		strings.Contains(msg, "Inspected target navigated")
}

// --- 격리 세계 ---

// ensureWorld는 유효한 격리 세계의 컨텍스트 ID를 돌려줍니다. 없으면 만듭니다.
func (s *Session) ensureWorld(ctx context.Context) (int, error) {
	s.mu.Lock()
	if s.worldID != 0 {
		id := s.worldID
		s.mu.Unlock()
		return id, nil
	}
	s.mu.Unlock()

	frameID := s.frameID
	if frameID == "" {
		var err error
		if frameID, err = s.mainFrameID(ctx); err != nil {
			return 0, err
		}
	}

	var world struct {
		ExecutionContextID int `json:"executionContextId"`
	}
	// 여기가 핵심입니다. Runtime 이벤트를 구독하지 않고도 실행 컨텍스트
	// 식별자를 직접 얻습니다.
	if err := s.conn.Call(ctx, s.sessionID, "Page.createIsolatedWorld", map[string]any{
		"frameId":   frameID,
		"worldName": worldName,
	}, &world); err != nil {
		return 0, fmt.Errorf("engine: 격리 세계 생성: %w", err)
	}
	if world.ExecutionContextID == 0 {
		return 0, errors.New("engine: 격리 세계 컨텍스트 ID가 0")
	}

	s.mu.Lock()
	s.worldID = world.ExecutionContextID
	s.mu.Unlock()

	return world.ExecutionContextID, nil
}

// invalidateWorld는 격리 세계를 무효화해 다음 평가 때 다시 만들게 합니다.
func (s *Session) invalidateWorld() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.worldID = 0
}

// enableDOM은 DOM 도메인을 한 번만 켭니다.
//
// 3층 프로브에 걸리지 않는 것은 실측으로 확인했지만, 그래도 필요해질
// 때까지 미룹니다. 켜지 않은 도메인은 탐지 표면이 아닙니다.
func (s *Session) enableDOM(ctx context.Context) error {
	s.domOnce.Do(func() {
		s.domErr = s.conn.Call(ctx, s.sessionID, "DOM.enable", nil, nil)
	})
	return s.domErr
}

func (s *Session) mainFrameID(ctx context.Context) (string, error) {
	var tree struct {
		FrameTree struct {
			Frame struct {
				ID string `json:"id"`
			} `json:"frame"`
		} `json:"frameTree"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "Page.getFrameTree", nil, &tree); err != nil {
		return "", fmt.Errorf("engine: 프레임 트리 조회: %w", err)
	}
	if tree.FrameTree.Frame.ID == "" {
		return "", errors.New("engine: 최상위 프레임 ID가 비어 있음")
	}
	return tree.FrameTree.Frame.ID, nil
}

// withTimeout은 동작 하나에 세션 기본 시간을 겁니다.
//
// 바깥 컨텍스트의 마감시한도 그대로 존중됩니다 — context.WithTimeout이
// 둘 중 이른 쪽을 택하기 때문입니다. 예전에는 바깥에 마감시한이 있으면
// 세션 시간을 통째로 무시했는데, 그러면 긴 컨텍스트 하나가 모든 동작의
// 상한을 덮어써서 "2초 안에 안 되면 실패" 같은 의도가 먹히지 않았습니다.
func (s *Session) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, s.opts.timeout())
}
