// Package unktest는 go test에서 unkongnown을 쓰기 위한 도우미입니다.
//
// # 왜 필요한가
//
// 브라우저 테스트가 실패하면 셀렉터 이름과 타임아웃만 남습니다. 정작
// 알아야 할 것 — 그때 화면에 무엇이 있었는지, 어떤 요청이 실패했는지 —
// 는 브라우저와 함께 사라집니다. 그래서 실패한 테스트에 한해 증거를
// 남깁니다. 성공까지 남기면 디스크만 채우고 정작 볼 것을 찾기 어렵습니다.
//
// # 무엇을 얼마에 얻는가 (실측)
//
// 페이지 오류를 보는 방법은 셋인데 값이 다릅니다.
//
//	격리 세계 리스너   JS 오류 0건    3층 안전   페이지에 안 보임
//	Log.enable        네트워크만     3층 안전   페이지에 안 보임
//	메인 세계 주입     JS 오류 다 봄  3층 안전   페이지에 보임
//
// 격리 세계는 메인 세계의 uncaught 오류를 아예 받지 못합니다(실측 0건).
// Runtime.enable은 3층에 걸려 금지, Console.enable도 Runtime을 암묵적으로
// 켜므로 금지입니다. 남은 통로가 Log 도메인인데 네트워크 오류만 옵니다.
//
// JS 오류까지 보려면 메인 세계에 주입해야 하고, 그러면 페이지가 우리를
// 볼 수 있습니다. Object.keys에는 안 잡히지만 `"__wkErrors" in globalThis`
// 는 참입니다. 3층이 아니라 2층 신호라 치명적이진 않아도 공짜는 아닙니다.
//
// 그래서 네트워크 오류는 기본으로 켜고, JS 오류는 CaptureJSErrors로
// 명시적으로 켜게 했습니다. 자기 앱을 테스트할 때는 켜도 되지만, 스텔스가
// 필요한 대상에서는 끈 채로 두어야 합니다.
package unktest

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/browser"
)

// Browser는 브라우저 탭 하나를 조종하는 세션입니다.
//
// engine.Session과 같은 것입니다. 이 패키지를 쓰는 테스트가 engine을
// 따로 임포트하지 않아도 되게 이름만 여기 둡니다. 나머지 타입은
// engine에서 직접 씁니다 — 별칭을 늘리면 같은 것에 이름이 둘이 되어
// 어느 쪽을 써야 할지 헷갈립니다.
type Browser = engine.Session

// defaultArtifactDir는 실패 증거를 남길 기본 위치입니다.
const defaultArtifactDir = "testdata/artifacts"

// TestingT는 이 패키지가 testing.T에서 실제로 쓰는 부분입니다.
//
// 구체 타입 대신 인터페이스를 받는 이유가 둘 있습니다. 하나는 *testing.B도
// 그대로 쓸 수 있다는 것이고, 다른 하나는 이 패키지 자신의 테스트입니다.
// 증거 저장은 t.Failed()가 참일 때만 도는데, 진짜 하위 테스트를 실패시키면
// 그 실패가 부모로 전파되어 우리 테스트가 빨갛게 됩니다. 실패를 흉내 낼
// 수 있어야 실패 경로를 검증할 수 있습니다.
type TestingT interface {
	Helper()
	Name() string
	Failed() bool
	Log(args ...any)
	Fatalf(format string, args ...any)
	Skip(args ...any)
	Skipf(format string, args ...any)
	Cleanup(func())
}

// Options는 테스트 세션 설정입니다.
type Options struct {
	// Engine은 브라우저 기동 설정입니다. 그대로 엔진에 넘어갑니다.
	Engine engine.Options

	// ArtifactDir가 비어 있으면 UNKONGNOWN_ARTIFACTS 환경변수를 보고,
	// 그것도 없으면 testdata/artifacts를 씁니다.
	ArtifactDir string

	// KeepOnSuccess가 참이면 성공한 테스트의 증거도 남깁니다.
	KeepOnSuccess bool

	// CaptureJSErrors가 참이면 페이지의 uncaught 오류와 거절된 프로미스를
	// 모읍니다.
	//
	// 대가가 있습니다. 메인 세계에 주입해야 하므로 페이지가 우리를 볼 수
	// 있습니다("__wkErrors" in globalThis === true). 자기 앱을 테스트할
	// 때는 켜고, 스텔스가 필요한 대상에서는 꺼 두십시오.
	CaptureJSErrors bool

	// Timeout은 세션 전체에 허용할 시간입니다. 0이면 2분.
	Timeout time.Duration
}

// Session은 실패 시 증거를 남기는 테스트용 세션입니다.
//
// *Browser를 품고 있으므로 Click·Fill 같은 조작을 그대로 부를 수 있습니다.
type Session struct {
	*Browser

	t    TestingT
	ctx  context.Context
	dir  string
	opts Options

	mu       sync.Mutex
	notes    []string
	netErrs  []string
	stopLogs func()
	logsDone chan struct{}
}

// New는 테스트용 브라우저 세션을 엽니다.
//
// Chrome이 없거나 -short면 테스트를 건너뜁니다. 세션 정리와 증거 저장은
// t.Cleanup으로 자동 처리하므로 호출자가 따로 할 일이 없습니다.
//
//	func TestLogin(t *testing.T) {
//	    s := unktest.New(t, unktest.Options{})
//	    ctx := s.Context()
//
//	    s.Navigate(ctx, "https://example.com/login")
//	    s.Fill(ctx, "#id", "user")
//	    s.Click(ctx, "button[type=submit]")
//	    if err := s.WaitFor(ctx, ".dashboard"); err != nil {
//	        t.Fatalf("로그인 후 대시보드가 안 뜸: %v", err)
//	    }
//	}
func New(t TestingT, opts Options) *Session {
	t.Helper()

	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	timeout := opts.Timeout
	if timeout == 0 {
		timeout = 2 * time.Minute
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)

	es, err := engine.Open(ctx, opts.Engine)
	if err != nil {
		cancel()
		t.Fatalf("브라우저 기동: %v", err)
	}

	s := &Session{
		Browser: es,
		t:       t,
		ctx:     ctx,
		dir:     artifactDir(opts.ArtifactDir),
		opts:    opts,
	}

	// 정리 순서가 중요합니다. t.Cleanup은 등록의 역순으로 돌기 때문에
	// 여기 적힌 순서와 실행 순서가 뒤집힙니다. 실행 순서는
	//   증거 저장 → 수집 중단 → 브라우저 종료 → 컨텍스트 취소
	// 가 되어야 합니다. 브라우저가 죽은 뒤에는 화면을 찍을 수 없습니다.
	t.Cleanup(cancel)
	t.Cleanup(func() { _ = es.Close() })
	t.Cleanup(s.stopCollecting)
	t.Cleanup(s.saveArtifacts)

	s.startCollecting()
	return s
}

func artifactDir(override string) string {
	if override != "" {
		return override
	}
	if v := os.Getenv("UNKONGNOWN_ARTIFACTS"); v != "" {
		return v
	}
	return defaultArtifactDir
}

// Context는 이 세션의 컨텍스트입니다. 모든 조작에 그대로 넘기면 됩니다.
func (s *Session) Context() context.Context { return s.ctx }

// Logf는 실패 시 증거 파일에도 함께 저장될 메모를 남깁니다.
//
// t.Logf와 달리 summary.txt에 들어갑니다. 화면 사진만 보고는 어느 단계에서
// 실패했는지 알기 어렵기 때문입니다.
func (s *Session) Logf(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	s.t.Log(line)

	s.mu.Lock()
	s.notes = append(s.notes, line)
	s.mu.Unlock()
}

// startCollecting은 배경에서 증거를 모으기 시작합니다.
func (s *Session) startCollecting() {
	s.collectNetworkErrors()
	if s.opts.CaptureJSErrors {
		s.collectJSErrors()
	}
}

func (s *Session) stopCollecting() {
	if s.stopLogs == nil {
		return
	}
	s.stopLogs()
	<-s.logsDone
}

// collectNetworkErrors는 Log 도메인으로 실패한 요청을 모읍니다.
//
// Log.enable은 3층 프로브에 걸리지 않고 페이지에도 보이지 않습니다.
// 다만 배달되는 것은 네트워크 오류뿐입니다 — console.error도, uncaught
// 예외도 오지 않습니다(실측). 그것들은 금지된 Runtime 도메인 소관입니다.
func (s *Session) collectNetworkErrors() {
	events, unsub := s.Conn().Subscribe("Log.entryAdded")

	if err := s.Conn().Call(s.ctx, s.SessionID(), "Log.enable", nil, nil); err != nil {
		unsub()
		s.t.Log(fmt.Sprintf("네트워크 오류 수집을 켜지 못함: %v", err))
		return
	}

	done := make(chan struct{})
	s.stopLogs, s.logsDone = unsub, done

	go func() {
		defer close(done)
		for ev := range events {
			var p struct {
				Entry struct {
					Source string `json:"source"`
					Level  string `json:"level"`
					Text   string `json:"text"`
					URL    string `json:"url"`
				} `json:"entry"`
			}
			if json.Unmarshal(ev.Params, &p) != nil || p.Entry.Level != "error" {
				continue
			}
			line := p.Entry.Text
			if p.Entry.URL != "" {
				line += "  ← " + p.Entry.URL
			}
			s.mu.Lock()
			s.netErrs = append(s.netErrs, line)
			s.mu.Unlock()
		}
	}()
}

// jsErrorHook은 메인 세계에 심을 오류 수집기입니다.
//
// 열거 불가 접근자로 숨겨 Object.keys에는 안 잡히지만, in 연산자와
// hasOwnProperty에는 잡힙니다. 완전히 숨길 방법은 없습니다.
const jsErrorHook = `(() => {
	if ("__wkErrors" in globalThis) return;
	const buf = [];
	addEventListener("error", (e) => {
		buf.push(String(e.message || e.error));
	});
	addEventListener("unhandledrejection", (e) => {
		buf.push("unhandled rejection: " + String(e.reason));
	});
	Object.defineProperty(globalThis, "__wkErrors", {
		get: () => buf.slice(), enumerable: false, configurable: true,
	});
})()`

func (s *Session) collectJSErrors() {
	// worldName을 주지 않으면 메인 세계입니다. 격리 세계에 심으면 메인
	// 세계의 오류를 못 받습니다(실측 0건).
	err := s.Conn().Call(s.ctx, s.SessionID(),
		"Page.addScriptToEvaluateOnNewDocument", map[string]any{
			"source": jsErrorHook,
		}, nil)
	if err != nil {
		s.t.Log(fmt.Sprintf("JS 오류 수집을 걸지 못함: %v", err))
	}
}

// jsErrors는 지금까지 쌓인 페이지 오류를 메인 세계에서 읽습니다.
func (s *Session) jsErrors(ctx context.Context) []string {
	if !s.opts.CaptureJSErrors {
		return nil
	}
	var res struct {
		Result struct {
			Value []string `json:"value"`
		} `json:"result"`
	}
	err := s.Conn().Call(ctx, s.SessionID(), "Runtime.evaluate", map[string]any{
		"expression":    `globalThis.__wkErrors || []`,
		"returnByValue": true,
	}, &res)
	if err != nil {
		return nil
	}
	return res.Result.Value
}

// saveArtifacts는 실패한 테스트의 증거를 남깁니다.
func (s *Session) saveArtifacts() {
	if !s.t.Failed() && !s.opts.KeepOnSuccess {
		return
	}

	base := filepath.Join(s.dir, safeName(s.t.Name()))
	if err := os.MkdirAll(base, 0o755); err != nil {
		s.t.Log(fmt.Sprintf("증거 디렉터리 생성 실패: %v", err))
		return
	}

	// 세션 컨텍스트는 이미 만료됐을 수 있습니다(타임아웃으로 실패한 경우).
	// 증거 수집에는 새 예산을 씁니다.
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	var saved []string
	write := func(name string, data []byte) {
		p := filepath.Join(base, name)
		if err := os.WriteFile(p, data, 0o644); err != nil {
			s.t.Log(fmt.Sprintf("%s 저장 실패: %v", name, err))
			return
		}
		saved = append(saved, p)
	}

	if png, err := s.Screenshot(ctx); err == nil {
		write("screen.png", png)
	} else {
		s.t.Log(fmt.Sprintf("화면 저장 실패: %v", err))
	}

	var html string
	if err := s.Eval(ctx, "document.documentElement.outerHTML", &html); err == nil {
		write("page.html", []byte(html))
	}

	write("summary.txt", []byte(s.summary(ctx)))

	if len(saved) > 0 {
		// 디렉터리만 적습니다. 파일을 낱낱이 적으면 CI 요약 줄을 잡아먹는데,
		// 정작 그 자리에 있어야 할 것은 실패 사유입니다.
		s.t.Log(fmt.Sprintf("실패 증거 %d건: %s", len(saved), base))
	}
}

// summary는 URL·제목·오류·메모를 한 파일에 모읍니다.
func (s *Session) summary(ctx context.Context) string {
	var b strings.Builder
	fmt.Fprintf(&b, "테스트 : %s\n", s.t.Name())

	if u, err := s.URL(ctx); err == nil {
		fmt.Fprintf(&b, "주소   : %s\n", u)
	}
	if title, err := s.Title(ctx); err == nil {
		fmt.Fprintf(&b, "제목   : %s\n", title)
	}

	s.mu.Lock()
	netErrs := append([]string(nil), s.netErrs...)
	notes := append([]string(nil), s.notes...)
	s.mu.Unlock()

	section(&b, "네트워크 오류", netErrs)
	if s.opts.CaptureJSErrors {
		section(&b, "페이지 JS 오류", s.jsErrors(ctx))
	} else {
		b.WriteString("\n페이지 JS 오류: 수집 안 함 " +
			"(Options.CaptureJSErrors로 켤 수 있으나 페이지에 노출됩니다)\n")
	}
	section(&b, "진행 기록", notes)

	return b.String()
}

func section(b *strings.Builder, title string, lines []string) {
	if len(lines) == 0 {
		return
	}
	fmt.Fprintf(b, "\n%s (%d건)\n", title, len(lines))
	for _, l := range lines {
		fmt.Fprintf(b, "  · %s\n", l)
	}
}

// safeName은 테스트 이름을 디렉터리 이름으로 쓸 수 있게 다듬습니다.
// 하위 테스트 이름에는 슬래시가 들어갑니다.
func safeName(name string) string {
	return strings.NewReplacer(
		"/", "_", " ", "_", ":", "_", "\\", "_", "*", "_", "?", "_",
	).Replace(name)
}
