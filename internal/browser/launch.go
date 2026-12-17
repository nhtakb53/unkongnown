// Package browser는 Chrome을 기동하고 CDP 엔드포인트를 찾아냅니다.
//
// # 플래그에 대한 원칙
//
// 실행 플래그 구성 자체가 지문의 일부입니다. 흔한 자동화 도구들은 편의를 위해
// 수십 개의 플래그를 기본으로 붙이는데(--disable-extensions, --no-sandbox,
// --disable-dev-shm-usage 등), 그 조합이 실제 사용자의 Chrome과 다르다는 것이
// 그 자체로 신호가 됩니다.
//
// 그래서 기본 플래그는 기동에 반드시 필요한 것만 넣습니다. 무엇을 더 붙일지는
// 호출자가 명시적으로 정합니다.
//
// # 남는 신호
//
// --user-data-dir로 새 프로필을 쓰면 방문 기록도 쿠키도 없습니다. 완전히
// 깨끗한 프로필도 그 자체로 신호이므로, 나중에 프로필을 유지·재사용하는
// 방식이 필요합니다.
package browser

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

// ErrNotFound는 Chrome 실행 파일을 찾지 못했다는 뜻입니다.
var ErrNotFound = errors.New("browser: Chrome 실행 파일을 찾을 수 없음")

// candidatePaths는 OS별로 Chrome이 설치되는 흔한 위치입니다.
//
// Chrome for Testing이 아니라 실제 배포된 Chrome을 우선합니다. 번들된
// Chromium은 TLS 스택 빌드 구성이 달라 JA4가 정품과 어긋납니다.
func candidatePaths() []string {
	switch runtime.GOOS {
	case "darwin":
		return []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Google Chrome Beta.app/Contents/MacOS/Google Chrome Beta",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	case "linux":
		return []string{
			"/usr/bin/google-chrome",
			"/usr/bin/google-chrome-stable",
			"/opt/google/chrome/chrome",
			"/usr/bin/chromium",
			"/usr/bin/chromium-browser",
		}
	case "windows":
		return []string{
			`C:\Program Files\Google\Chrome\Application\chrome.exe`,
			`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`,
		}
	default:
		return nil
	}
}

// FindExecutable은 Chrome 실행 파일 경로를 찾습니다.
// UNKONGNOWN_CHROME 환경변수가 있으면 그것을 우선합니다.
func FindExecutable() (string, error) {
	if p := os.Getenv("UNKONGNOWN_CHROME"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("browser: UNKONGNOWN_CHROME=%s: %w", p, err)
		}
		return p, nil
	}
	for _, p := range candidatePaths() {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", ErrNotFound
}

// Options는 기동 설정입니다.
type Options struct {
	// ExecPath가 비어 있으면 FindExecutable로 찾습니다.
	ExecPath string

	// UserDataDir가 비어 있으면 임시 디렉터리를 만들고 Close에서 지웁니다.
	UserDataDir string

	// Headless가 참이면 --headless=new로 띄웁니다.
	//
	// Chrome 132부터 기본 헤드리스가 "new headless"(실제 Chrome)입니다.
	// 경량 chrome-headless-shell은 별도 바이너리로 분리되었습니다.
	Headless bool

	// IgnoreCertErrors는 자체 서명 인증서를 받아들이게 합니다.
	// 로컬 프로브 서버에 붙을 때만 씁니다.
	IgnoreCertErrors bool

	// ExtraArgs는 추가 플래그입니다. 지문에 영향을 주므로 신중히 씁니다.
	ExtraArgs []string

	// StartupTimeout은 CDP 엔드포인트가 뜨기를 기다릴 시간입니다.
	StartupTimeout time.Duration

	// Stderr가 nil이 아니면 Chrome의 표준 에러를 그리로도 흘립니다.
	//
	// nil이어도 마지막 몇 KB는 항상 붙잡아 둡니다. 기동에 실패했을 때
	// 이유가 거기에만 있기 때문입니다(StderrTail 참고).
	Stderr io.Writer
}

// Chrome은 기동된 브라우저 프로세스입니다.
type Chrome struct {
	// WebSocketURL은 브라우저 수준 CDP 엔드포인트입니다.
	WebSocketURL string

	// DebugPort는 원격 디버깅 포트입니다.
	DebugPort string

	cmd         *exec.Cmd
	userDir     string
	ownsUserDir bool

	// failed는 CDP가 뜨지 않은 채 닫는 중인지입니다.
	failed bool

	// stderr는 Chrome이 표준 에러에 남긴 마지막 몇 KB입니다.
	stderr *tailBuffer

	// logDone은 표준 에러를 읽던 고루틴이 끝나면 닫힙니다.
	logDone chan struct{}

	// stopReading은 그 고루틴을 깨워 끝냅니다. 여러 번 불러도 됩니다.
	stopReading func()
}

// Launch는 Chrome을 기동하고 CDP 엔드포인트가 준비될 때까지 기다립니다.
func Launch(ctx context.Context, opts Options) (*Chrome, error) {
	exe := opts.ExecPath
	if exe == "" {
		found, err := FindExecutable()
		if err != nil {
			return nil, err
		}
		exe = found
	}

	userDir, owns := opts.UserDataDir, false
	if userDir == "" {
		d, err := os.MkdirTemp("", "unkongnown-profile-")
		if err != nil {
			return nil, fmt.Errorf("browser: 프로필 디렉터리 생성: %w", err)
		}
		userDir, owns = d, true
	}

	c := &Chrome{userDir: userDir, ownsUserDir: owns}

	// 프로필을 다시 쓰는 경우 지난번 DevToolsActivePort가 남아 있습니다.
	//
	// 그대로 두면 아래 대기 루프가 그 파일을 즉시 읽고 죽은 포트를
	// 돌려줍니다. Chrome이 새 포트를 쓰기 전에 반환되기 때문입니다.
	// 실측에서 프로필 재사용이 "connection refused"로 실패한 원인이
	// 이것이었습니다. 지워 두면 Chrome이 준비됐을 때 새로 씁니다.
	if err := removeStaleDevToolsPort(userDir); err != nil {
		return nil, err
	}

	// 포트 0을 주면 Chrome이 빈 포트를 골라 DevToolsActivePort 파일에 씁니다.
	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + userDir,
		"--no-first-run",
		"--no-default-browser-check",
		"about:blank",
	}
	if opts.Headless {
		args = append([]string{"--headless=new"}, args...)
	}
	if opts.IgnoreCertErrors {
		args = append([]string{"--ignore-certificate-errors"}, args...)
	}
	args = append(opts.ExtraArgs, args...)

	cmd := exec.Command(exe, args...)

	// Chrome의 표준 에러를 붙잡아 둡니다.
	//
	// 기동에 실패하면 우리에게 보이는 것은 "DevToolsActivePort가 없다"
	// 뿐인데, 그 말로는 아무것도 알 수 없습니다. 죽은 이유는 Chrome이
	// 표준 에러에 적고 갑니다. 실제로 CI에서 브라우저 테스트 155건이
	// 이유 없이 실패했고, 원인(러너가 user namespace를 막음)은 우리가
	// 버리고 있던 그 출력에 적혀 있었습니다.
	//
	// 파이프를 직접 만듭니다. os/exec에 *os.File이 아닌 Writer를 주면
	// 그쪽이 복사 고루틴을 띄우는데, 그 고루틴은 cmd.Wait에서만
	// 정리됩니다. 우리는 Process.Wait을 쓰므로 영영 남습니다.
	pr, pw, err := os.Pipe()
	if err != nil {
		c.cleanup()
		return nil, fmt.Errorf("browser: 표준 에러 파이프: %w", err)
	}
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_, _ = pr.Close(), pw.Close()
		c.cleanup()
		return nil, fmt.Errorf("browser: 기동 %s: %w", exe, err)
	}
	c.cmd = cmd

	// 부모가 쥔 쓰기 끝을 놓아야 자식이 죽을 때 읽기 쪽에 EOF가 옵니다.
	// 쥐고 있으면 프로세스가 끝나도 아래 고루틴이 영원히 기다립니다.
	_ = pw.Close()
	c.readStderr(pr, opts.Stderr)

	timeout := opts.StartupTimeout
	if timeout == 0 {
		timeout = 20 * time.Second
	}
	port, path, err := waitForDevToolsPort(ctx, userDir, timeout)
	if err != nil {
		c.failed = true

		// 먼저 닫습니다. Close가 남은 출력을 다 읽고 오므로, 그 뒤에야
		// Chrome이 남긴 말이 온전합니다.
		_ = c.Close()
		return nil, fmt.Errorf("%w%s", err, c.stderrHint())
	}

	c.DebugPort = port
	c.WebSocketURL = "ws://127.0.0.1:" + port + path
	return c, nil
}

// waitForDevToolsPort는 Chrome이 프로필 디렉터리에 남기는
// removeStaleDevToolsPort는 지난 실행이 남긴 엔드포인트 파일을 지웁니다.
//
// 없으면 아무 일도 하지 않습니다. 지우지 못하면 오류입니다. 남겨 두면
// 죽은 포트에 붙으려 하다 알 수 없는 이유로 실패하기 때문입니다.
func removeStaleDevToolsPort(userDir string) error {
	file := filepath.Join(userDir, devToolsPortFile)
	if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("browser: 지난 %s 제거: %w", devToolsPortFile, err)
	}
	return nil
}

// devToolsPortFile은 Chrome이 CDP 엔드포인트를 적어 두는 파일 이름입니다.
const devToolsPortFile = "DevToolsActivePort"

// DevToolsActivePort 파일을 기다렸다가 읽습니다.
//
// 파일은 두 줄입니다.
//
//	57123
//	/devtools/browser/8f3a…
func waitForDevToolsPort(ctx context.Context, userDir string, timeout time.Duration) (port, path string, err error) {
	file := filepath.Join(userDir, devToolsPortFile)
	deadline := time.Now().Add(timeout)

	for {
		port, path, err = readDevToolsPort(file)
		if err == nil {
			return port, path, nil
		}
		if time.Now().After(deadline) {
			return "", "", fmt.Errorf("browser: %s 안에 CDP 엔드포인트가 준비되지 않음: %w", timeout, err)
		}
		select {
		case <-ctx.Done():
			return "", "", ctx.Err()
		case <-time.After(25 * time.Millisecond):
		}
	}
}

func readDevToolsPort(file string) (port, path string, err error) {
	f, err := os.Open(file)
	if err != nil {
		return "", "", err
	}
	defer f.Close()

	sc := bufio.NewScanner(f)
	if !sc.Scan() {
		return "", "", errors.New("browser: DevToolsActivePort가 비어 있음")
	}
	port = strings.TrimSpace(sc.Text())
	if !sc.Scan() {
		return "", "", errors.New("browser: DevToolsActivePort에 경로 줄이 없음")
	}
	path = strings.TrimSpace(sc.Text())

	if port == "" || path == "" {
		return "", "", errors.New("browser: DevToolsActivePort 내용이 불완전함")
	}
	return port, path, nil
}

// gracePeriod는 강제 종료 전에 정중한 종료를 기다리는 시간입니다.
const gracePeriod = 3 * time.Second

// Close는 브라우저를 종료하고, 우리가 만든 임시 프로필을 지웁니다.
func (c *Chrome) Close() error {
	var err error
	if c.cmd != nil && c.cmd.Process != nil {
		err = c.terminate()
	}
	// 뜨지 못한 Chrome은 자식을 정리하지 못합니다. 남은 자식이 표준 에러를
	// 쥐고 있으면 아래에서 유예를 통째로 기다리므로 그 전에 치웁니다.
	if c.failed && c.ownsUserDir && c.userDir != "" {
		sweepProfile(c.userDir)
	}
	c.stopLogging()
	c.cleanup()
	return err
}

// terminate는 브라우저를 정중히 종료시키고, 응하지 않으면 강제 종료합니다.
//
// 곧바로 Kill하면 렌더러·GPU 같은 자식 프로세스가 살아남습니다. 그들이
// 프로필 디렉터리에 계속 쓰기 때문에, 지운 디렉터리가 되살아나 임시 파일이
// 쌓입니다. 먼저 정중히 요청해서 Chrome이 자식들을 정리할 틈을 줍니다.
func (c *Chrome) terminate() error {
	exited := make(chan struct{})
	go func() {
		_, _ = c.cmd.Process.Wait()
		close(exited)
	}()

	// Windows에서는 Interrupt를 지원하지 않으므로 오류를 무시하고
	// 아래의 강제 종료로 넘어갑니다.
	_ = c.cmd.Process.Signal(os.Interrupt)

	select {
	case <-exited:
		return nil
	case <-time.After(gracePeriod):
	}

	if err := c.cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return fmt.Errorf("browser: 강제 종료: %w", err)
	}
	<-exited
	return nil
}

// cleanup은 우리가 만든 임시 프로필을 지웁니다.
//
// 자식 프로세스가 늦게 정리되면서 디렉터리를 다시 만드는 경우가 있어
// 사라진 것을 확인할 때까지 몇 번 재시도합니다.
func (c *Chrome) cleanup() {
	if !c.ownsUserDir || c.userDir == "" {
		return
	}
	defer func() { c.userDir = "" }()

	for attempt := range 5 {
		_ = os.RemoveAll(c.userDir)
		if _, err := os.Stat(c.userDir); os.IsNotExist(err) {
			return
		}
		time.Sleep(time.Duration(attempt+1) * 40 * time.Millisecond)
	}
}
