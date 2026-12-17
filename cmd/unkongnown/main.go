// Command unkongnown은 계측 하네스의 CLI입니다.
//
//	unkongnown probe                       계측 서버를 띄우고 접속마다 지문을 보여줍니다
//	unkongnown capture -o golden.json      한 번 접속받아 지문을 파일로 저장합니다
//	unkongnown diff golden.json new.json   두 캡처를 비교합니다
//
// 전형적인 사용 흐름:
//
//	# 1. 사람이 직접 연 진짜 Chrome으로 기준을 잡습니다
//	unkongnown capture -open -label "Chrome 151 수동" -o testdata/golden/chrome-151-darwin.json
//
//	# 2. 나중에 unkongnown이 몬 브라우저로 다시 캡처합니다
//	unkongnown capture -o /tmp/actual.json
//
//	# 3. 차이를 봅니다. 그 차이가 곧 할 일 목록입니다.
//	unkongnown diff testdata/golden/chrome-151-darwin.json /tmp/actual.json
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/enginea"
	"github.com/nhtakb53/unkongnown/internal/behavior"
	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/golden"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
)

func main() {
	if len(os.Args) < 2 {
		usage()
		os.Exit(2)
	}

	var err error
	switch os.Args[1] {
	case "probe":
		err = cmdProbe(os.Args[2:])
	case "capture":
		err = cmdCapture(os.Args[2:])
	case "diff":
		err = cmdDiff(os.Args[2:])
	case "behavior":
		err = cmdBehavior(os.Args[2:])
	case "external":
		err = cmdExternal(os.Args[2:])
	case "junit":
		err = cmdJUnit(os.Args[2:])
	case "session":
		err = cmdSession(os.Args[2:])
	case "-h", "--help", "help":
		usage()
		return
	default:
		fmt.Fprintf(os.Stderr, "알 수 없는 명령: %s\n\n", os.Args[1])
		usage()
		os.Exit(2)
	}

	if err != nil {
		fmt.Fprintf(os.Stderr, "오류: %v\n", err)
		os.Exit(1)
	}
}

func usage() {
	fmt.Fprint(os.Stderr, `unkongnown — 브라우저 지문 계측 하네스

사용법:
  unkongnown probe [-addr ADDR]
        계측 서버를 띄웁니다. 접속할 때마다 지문을 로그로 보여줍니다.

  unkongnown capture -o FILE [-label NAME] [-addr ADDR] [-timeout D] [-v]
        접속을 한 번 받아 지문을 FILE로 저장합니다.
        접속 방법을 셋 중 하나로 고릅니다.
          -open     기본 브라우저를 엽니다 (골든 기준선용, 사람이 클릭)
          -engine   unkongnown 엔진으로 엽니다 (자기 측정용)
          -self     Go 표준 HTTP 클라이언트로 붙습니다 (JS 없음)
          -engine-a Engine A로 붙습니다 (uTLS, 브라우저 없음, JS 없음)
        아무것도 주지 않으면 접속을 기다리기만 합니다.

  unkongnown diff [-all] GOLDEN ACTUAL
        두 캡처를 비교합니다. -all은 일치 항목도 함께 보여줍니다.
        불일치가 있으면 종료 코드 1입니다.

  unkongnown behavior DIR TARGET [-all]
        DIR의 사람 조작 표본들로 분포를 잡고 TARGET을 판정합니다.
        행동은 매번 다르므로 단일 비교가 아니라 범위 판정입니다.

  unkongnown session -o FILE [-open|-engine|-self] [-think] [-label NAME]
        세션 축을 잽니다 — 요청 하나가 아니라 요청들 사이의 관계.
        작은 다단계 흐름(목록→상세→입력→완료)을 서빙하고 기록합니다.
          -open     사람이 브라우저에서 밟습니다 (기준선용)
          -engine   엔진이 밟습니다  -think를 주면 단계 사이에 쉽니다
          -self     Go 표준 클라이언트로 밟습니다 (아래쪽 대조군)
        unkongnown session -diff 사람.json 대상.json 으로 비교합니다.

  unkongnown junit [-i FILE] [-o FILE] [-artifacts DIR] [-name NAME] [-q]
        go test -json 출력을 JUnit XML로 옮깁니다 (CI 대시보드용).
        -artifacts를 주면 실패에 증거 디렉터리 경로를 붙입니다.
        입력이 없으면 표준입력, 출력이 없으면 표준출력을 씁니다.

  unkongnown external [-o DIR] [-only NAMES] [-headful] [URL...]
        공개 지문 분석 페이지를 돌며 판정을 수집합니다.
        우리 프로브가 재지 않는 항목을 외부 시각으로 확인하는 용도입니다.

engine 모드 추가 옵션:
  -headful         화면 있는 창으로 띄웁니다 (기본은 헤드리스)
  -lang LANGS      Accept-Language와 navigator.languages (예: "ko,en-US,en")
  -behavior        행동 계측 페이지를 열고 조작합니다
  -seed N          타이밍·궤적 난수 시드 (0이면 매번 다름)
  -profile NAME    이름 붙은 지속 프로필 (비우면 매번 새 임시 프로필)
                   방문 기록과 저장소가 실행 사이에 쌓입니다.

capture 추가 옵션:
  -webrtc          ICE 후보까지 수집합니다. 외부 STUN 서버를 부르므로 기본은 꺼짐.
`)
}

// newLogger는 표준 에러로 나가는 로거를 만듭니다.
func newLogger(verbose bool) *slog.Logger {
	level := slog.LevelInfo
	if verbose {
		level = slog.LevelDebug
	}
	return slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: level}))
}

// probeHost는 계측 서버에 접속할 때 쓰는 호스트명입니다.
//
// localhost를 그대로 쓰지 않습니다. 쿠키는 포트가 아니라 호스트 단위로
// 범위가 정해지므로, localhost의 다른 애플리케이션이 심은 세션 쿠키가
// 우리 프로브로 전송됩니다. 실제로 초기 기준선에 개발 중이던 앱의
// 관리자 JWT가 통째로 담겼습니다.
//
// *.localhost는 RFC 6761에 따라 브라우저가 루프백으로 해석하면서도
// 쿠키 관점에서는 별개의 호스트입니다.
const probeHost = "wk-probe.localhost"

// newServer는 인증서를 준비하고 프로브 서버를 소켓 바인딩까지 준비합니다.
func newServer(addr string, h http.Handler, log *slog.Logger) (*probe.Server, error) {
	// 인증서를 유지해야 브라우저가 예외를 기억합니다. 매번 새로 만들면
	// 경고를 통과할 때 재이동이 일어나 Cache-Control: max-age=0이 붙고,
	// 기준선이 "새로고침한 요청"이 되어 버립니다.
	cert, err := selfsign.LoadOrCreate(selfsign.DefaultCertPath(),
		probeHost, "localhost", "127.0.0.1", "::1")
	if err != nil {
		return nil, fmt.Errorf("인증서 준비: %w", err)
	}
	srv := &probe.Server{Addr: addr, Cert: cert, Handler: h, Log: log}
	if err := srv.Listen(); err != nil {
		return nil, fmt.Errorf("소켓 열기: %w", err)
	}
	return srv, nil
}

// --- probe ---

func cmdProbe(args []string) error {
	fs := flag.NewFlagSet("probe", flag.ExitOnError)
	addr := fs.String("addr", "127.0.0.1:8443", "수신 주소")
	verbose := fs.Bool("v", false, "디버그 로그")
	_ = fs.Parse(args)

	log := newLogger(*verbose)

	col := &probe.Collector{RequireJS: true}
	srv, err := newServer(*addr, col.Handler(), log)
	if err != nil {
		return err
	}
	printBanner(srv)

	// 완성되는 캡처마다 요약을 찍습니다.
	go func() {
		for {
			c, err := col.Wait(context.Background())
			if err != nil {
				return
			}
			printSummary(c)
		}
	}()

	return srv.Serve()
}

// --- capture ---

func cmdCapture(args []string) error {
	fs := flag.NewFlagSet("capture", flag.ExitOnError)
	out := fs.String("o", "", "저장할 파일 경로 (필수)")
	label := fs.String("label", "", "캡처 이름 (예: \"Chrome 152 수동\")")
	addr := fs.String("addr", "127.0.0.1:8443", "수신 주소")
	openBrowser := fs.Bool("open", false, "기본 브라우저로 자동 열기")
	useEngine := fs.Bool("engine", false, "unkongnown 엔진으로 열기 (자기 측정)")
	self := fs.Bool("self", false, "브라우저 대신 Go 표준 클라이언트로 자기 자신에 접속")
	engineA := fs.Bool("engine-a", false, "브라우저 없이 Engine A(uTLS)로 접속")
	headful := fs.Bool("headful", false, "engine 모드에서 화면 있는 창으로 띄우기")
	profileName := fs.String("profile", "",
		"이름 붙은 지속 프로필을 씁니다 (비우면 매번 새 임시 프로필)")
	lang := fs.String("lang", "", "engine 모드의 Accept-Language (예: \"ko,en-US,en\")")
	behavior := fs.Bool("behavior", false, "행동 계측 페이지 (마우스 궤적·키 타이밍)")
	webrtc := fs.Bool("webrtc", false, "WebRTC ICE 후보까지 수집 (외부 STUN 서버 호출)")
	seed := fs.Int64("seed", 0, "engine 모드 타이밍·궤적 난수 시드 (0이면 매번 다름)")
	timeout := fs.Duration("timeout", 2*time.Minute, "접속 대기 시간")
	verbose := fs.Bool("v", false, "디버그 로그")
	_ = fs.Parse(args)

	if *out == "" {
		return fmt.Errorf("-o 로 저장 경로를 지정하세요")
	}
	if n := countTrue(*openBrowser, *useEngine, *self, *engineA); n > 1 {
		return fmt.Errorf("-open, -engine, -self 중 하나만 쓸 수 있습니다")
	}
	if *label == "" {
		switch {
		case *self:
			*label = "Go net/http (uTLS 없음)"
		case *engineA:
			*label = "unkongnown Engine A (uTLS, 브라우저 없음)"
		case *useEngine:
			*label = "unkongnown Engine B"
			if *headful {
				*label += " (헤드풀)"
			}
		}
	}

	log := newLogger(*verbose)

	// -self는 Go HTTP 클라이언트로 붙으므로 JS가 실행되지 않습니다.
	// 그 경우 페이지 로드만으로 캡처를 완성해야 무한정 기다리지 않습니다.
	if (*self || *engineA) && *behavior {
		return fmt.Errorf("-behavior는 조작이 필요하므로 -self와 함께 쓸 수 없습니다")
	}

	col := &probe.Collector{
		Label: *label, RequireJS: !*self && !*engineA, Behavior: *behavior, WebRTC: *webrtc,
	}

	srv, err := newServer(*addr, col.Handler(), log)
	if err != nil {
		return err
	}
	defer srv.Close()

	go func() { _ = srv.Serve() }()

	url := fmt.Sprintf("https://%s:%s/", probeHost, port(srv))
	printBanner(srv)

	switch {
	case *openBrowser:
		if err := openURL(url); err != nil {
			log.Warn("브라우저 자동 열기 실패", "err", err)
		}
	case *self:
		go func() {
			if err := selfConnect(url); err != nil {
				log.Error("자체 접속 실패", "err", err)
			}
		}()

	case *engineA:
		go func() {
			if err := engineAConnect(url); err != nil {
				log.Error("Engine A 접속 실패", "err", err)
			}
		}()
	case *useEngine:
		stop, err := engineVisit(url, engineVisitOpts{
			headful:  *headful,
			lang:     *lang,
			timeout:  *timeout,
			interact: *behavior,
			seed:     *seed,
			profile:  *profileName,
		})
		if err != nil {
			return err
		}
		defer stop()
	}
	switch {
	case *behavior && *openBrowser:
		fmt.Fprintf(os.Stderr, "  ⚠ 페이지의 버튼을 누르고 입력란에 글자를 치세요.\n")
		fmt.Fprintf(os.Stderr, "    평소처럼 움직이면 됩니다. 일부러 천천히 하지 마세요.\n\n")
	case col.RequireJS:
		fmt.Fprintf(os.Stderr, "  ⚠ 골든을 뜰 때는 DevTools를 닫아 두세요.\n")
		fmt.Fprintf(os.Stderr, "    열려 있으면 CDP 프로브가 참으로 나와 기준선이 오염됩니다.\n\n")
	}
	fmt.Fprintf(os.Stderr, "  접속을 기다리는 중... (최대 %s)\n\n", *timeout)

	c, err := col.WaitTimeout(*timeout)
	if err != nil {
		return err
	}

	// 브라우저 버전을 함께 남깁니다. UA에는 major만 실려서, 어느 빌드에서
	// 뜬 골든인지는 바이너리에 물어봐야 압니다. JS를 실행하지 않는
	// 클라이언트(-self, -engine-a)는 브라우저가 아니므로 건너뜁니다.
	if !*self && !*engineA {
		if v, verr := browser.DetectVersion(context.Background(), ""); verr == nil {
			c.Browser = &v
		} else {
			fmt.Fprintf(os.Stderr, "  (브라우저 버전을 확인하지 못함: %v)\n", verr)
		}
	}

	if err := golden.Save(*out, c); err != nil {
		return err
	}
	fmt.Fprintf(os.Stderr, "  ✓ 저장됨: %s\n", *out)
	if c.Browser != nil {
		fmt.Fprintf(os.Stderr, "    브라우저 %s\n", c.Browser)
	}
	printSummary(c)
	return nil
}

// printSummary는 캡처 한 건의 요약을 표준 에러로 찍습니다.
func printSummary(c *probe.Capture) {
	fmt.Fprintf(os.Stderr, "    JA4   %s\n", c.Network.JA4.JA4)
	if c.HTTP2 != nil {
		fmt.Fprintf(os.Stderr, "    h2    %s\n", c.HTTP2.Akamai)
	}
	fmt.Fprintf(os.Stderr, "    UA    %s\n", c.HTTP.UserAgent)

	if c.JS == nil {
		fmt.Fprintf(os.Stderr, "    js    없음 (JS를 실행하지 않는 클라이언트)\n\n")
		return
	}
	fmt.Fprintf(os.Stderr, "    js    프로브 %d개", len(c.JS.Probes))
	if n := len(c.JS.Errors); n > 0 {
		fmt.Fprintf(os.Stderr, ", 실패 %d개", n)
	}
	fmt.Fprintln(os.Stderr)

	// 3층은 별도로 강조합니다. 판정이 갈리는 층이라서요.
	for _, k := range []string{"cdp.error_stack_getter", "cdp.proto_proxy_trap", "cdp.prepare_stack_trace"} {
		if v, ok := c.JS.Probes[k]; ok {
			mark := "✓"
			if v == true {
				mark = "✗ 탐지됨"
			}
			fmt.Fprintf(os.Stderr, "    %-26s %s\n", k, mark)
		}
	}
	fmt.Fprintln(os.Stderr)
}

// --- diff ---

func cmdDiff(args []string) error {
	fs := flag.NewFlagSet("diff", flag.ExitOnError)
	all := fs.Bool("all", false, "일치 항목도 함께 표시")
	_ = fs.Parse(args)

	if fs.NArg() != 2 {
		return fmt.Errorf("사용법: unkongnown diff [-all] GOLDEN ACTUAL")
	}

	want, err := golden.Load(fs.Arg(0))
	if err != nil {
		return err
	}
	got, err := golden.Load(fs.Arg(1))
	if err != nil {
		return err
	}

	d := golden.Compare(want, got)
	d.Write(os.Stdout, *all)

	// 불일치가 있으면 종료 코드 1 — CI에서 회귀 테스트로 쓸 수 있게.
	if !d.Equal() {
		os.Exit(1)
	}
	return nil
}

// --- behavior ---

func cmdBehavior(args []string) error {
	fs := flag.NewFlagSet("behavior", flag.ExitOnError)
	all := fs.Bool("all", false, "범위 안에 든 지표도 함께 표시")
	_ = fs.Parse(args)

	if fs.NArg() != 2 {
		return fmt.Errorf("사용법: unkongnown behavior 표본디렉터리 대상파일")
	}
	dir, targetPath := fs.Arg(0), fs.Arg(1)

	// 대상 파일이 표본 디렉터리 안에 있으면 자기 자신을 기준으로 삼게 되므로
	// 제외합니다.
	humans, names, err := behavior.LoadSamples(dir, filepath.Base(targetPath))
	if err != nil {
		return err
	}
	if len(humans) == 0 {
		return fmt.Errorf("%s 에 유효한 사람 표본이 없습니다 "+
			"(behavior.completed가 참인 것만 셉니다)", dir)
	}

	// 대상도 디렉터리를 받습니다. 엔진 출력이 난수라 여러 번 재야
	// 판정이 안정됩니다.
	var targets []*probe.Capture
	if info, err := os.Stat(targetPath); err == nil && info.IsDir() {
		targets, _, err = behavior.LoadSamples(targetPath)
		if err != nil {
			return err
		}
	} else {
		t, err := golden.Load(targetPath)
		if err != nil {
			return err
		}
		targets = []*probe.Capture{t}
	}

	rep, err := behavior.Analyze(humans, targets)
	if err != nil {
		return err
	}

	fmt.Fprintf(os.Stderr, "  표본: %s\n", strings.Join(names, ", "))
	rep.Write(os.Stdout, *all)

	if len(rep.Outliers()) > 0 {
		os.Exit(1)
	}
	return nil
}

// --- 공용 ---

func port(s *probe.Server) string {
	_, p, _ := splitHostPort(s.BoundAddr().String())
	return p
}

func splitHostPort(s string) (host, p string, ok bool) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] == ':' {
			return s[:i], s[i+1:], true
		}
	}
	return s, "", false
}

func printBanner(s *probe.Server) {
	fmt.Fprintf(os.Stderr, "\n  unkongnown probe → https://%s:%s/\n", probeHost, port(s))
	fmt.Fprintf(os.Stderr, "  (첫 접속에만 인증서 경고가 뜹니다. 고급 → 계속 진행)\n")
	fmt.Fprintf(os.Stderr, "  인증서: %s\n\n", selfsign.DefaultCertPath())
}

// selfConnect는 Go 표준 라이브러리 클라이언트로 프로브 서버에 한 번 접속합니다.
//
// 브라우저 없이 재현 가능한 기준선을 얻기 위한 장치입니다. 여기서 나오는 지문이
// 곧 "uTLS를 붙이기 전 Engine A"의 모습이므로, Chrome 골든과 비교하면
// Engine A가 채워야 할 격차가 그대로 드러납니다.
func selfConnect(url string) error {
	// 자체 접속은 프로브 호스트명을 그대로 씁니다.
	c := &http.Client{
		Transport: &http2.Transport{
			TLSClientConfig: &tls.Config{InsecureSkipVerify: true},
		},
		Timeout: 15 * time.Second,
	}
	resp, err := c.Get(url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// engineAConnect는 브라우저 없이 Engine A로 붙습니다.
//
// -self(Go 표준 클라이언트)와 나란히 두면 uTLS가 무엇을 바꾸는지
// 한눈에 보입니다. JS는 실행되지 않으므로 0·1층만 채워집니다.
func engineAConnect(url string) error {
	c := enginea.New(enginea.Options{
		InsecureSkipVerify: true,
		Timeout:            15 * time.Second,
	})
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	resp, err := c.Get(ctx, url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	_, err = io.Copy(io.Discard, resp.Body)
	return err
}

// engineVisitOpts는 엔진 방문 설정입니다.
type engineVisitOpts struct {
	headful bool
	lang    string
	timeout time.Duration

	// interact가 참이면 행동 계측 페이지의 조작을 수행합니다.
	// 로드만으로는 마우스도 키보드도 기록되지 않습니다.
	interact bool

	// profile이 비어 있지 않으면 이름 붙은 지속 프로필을 씁니다.
	profile string

	// seed는 타이밍·궤적 난수의 시드입니다. 0이면 매번 다릅니다.
	seed int64
}

// engineVisit은 unkongnown 엔진으로 계측 페이지를 엽니다.
//
// 도구가 자기 자신을 측정하는 경로입니다. 여기서 나온 캡처를 골든과 비교하면
// 우리가 만든 것이 진짜 Chrome과 무엇이 다른지 그대로 나옵니다.
//
// 세션 정리 함수를 돌려줍니다. 캡처가 저장될 때까지 브라우저를 살려둬야
// 하므로 호출자가 defer로 잡습니다.
func engineVisit(url string, o engineVisitOpts) (func(), error) {
	ctx, cancel := context.WithTimeout(context.Background(), o.timeout)

	s, err := engine.Open(ctx, engine.Options{
		Headless:         !o.headful,
		IgnoreCertErrors: true, // 계측 서버는 자체 서명 인증서를 씁니다.
		AcceptLanguage:   o.lang,
		Seed:             o.seed,
		Timeout:          o.timeout,
		ProfileName:      o.profile,
	})
	if err != nil {
		cancel()
		return nil, fmt.Errorf("엔진 기동: %w", err)
	}

	stop := func() {
		_ = s.Close()
		cancel()
	}
	if err := s.Navigate(ctx, url); err != nil {
		stop()
		return nil, fmt.Errorf("엔진 이동: %w", err)
	}

	if o.interact {
		if err := behaviorInteraction(ctx, s); err != nil {
			stop()
			return nil, err
		}
	}
	return stop, nil
}

// behaviorInteraction은 행동 계측 페이지가 요구하는 조작을 수행합니다.
//
// 사람이 하는 것과 같은 순서입니다 — 버튼을 누르고 입력란에 칩니다.
// 페이지는 입력이 멎고 잠시 지나면 스스로 결과를 전송합니다.
func behaviorInteraction(ctx context.Context, s *engine.Session) error {
	// 첫 클릭 전에는 쉬지 않습니다. 사람 표본에서 첫 클릭까지의 이동이
	// 1~40회였는데, 여기서 쉬면 배회만으로 그 수를 넘깁니다.
	if err := s.Click(ctx, "#target"); err != nil {
		return fmt.Errorf("행동 계측 클릭: %w", err)
	}
	// 클릭 결과를 확인하고 다음 동작으로 넘어가기까지의 간격.
	if err := s.Think(ctx); err != nil {
		return fmt.Errorf("행동 계측 대기: %w", err)
	}
	// 사람 표본과 글자 수를 맞춥니다 (실측 18~25자).
	//
	// 길이가 다르면 키 타이밍 통계를 비교할 수 없습니다. 9자로는 표본이
	// 너무 적어 평균·표준편차가 크게 흔들립니다.
	if err := s.Fill(ctx, "#field", "unkongnown behavior 01"); err != nil {
		return fmt.Errorf("행동 계측 입력: %w", err)
	}
	// 다 치고 나서도 곧바로 자리를 뜨지 않습니다.
	return s.Think(ctx)
}

func countTrue(bs ...bool) int {
	n := 0
	for _, b := range bs {
		if b {
			n++
		}
	}
	return n
}

// openURL은 OS 기본 방식으로 URL을 엽니다.
func openURL(url string) error {
	switch runtime.GOOS {
	case "darwin":
		return exec.Command("open", url).Start()
	case "linux":
		return exec.Command("xdg-open", url).Start()
	case "windows":
		return exec.Command("rundll32", "url.dll,FileProtocolHandler", url).Start()
	default:
		return fmt.Errorf("이 OS에서는 자동 열기를 지원하지 않습니다: %s", runtime.GOOS)
	}
}
