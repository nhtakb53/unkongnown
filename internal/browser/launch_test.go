package browser

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

func requireChrome(t *testing.T) string {
	t.Helper()
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}
	exe, err := FindExecutable()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}
	return exe
}

func TestLaunchAndClose(t *testing.T) {
	exe := requireChrome(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{ExecPath: exe, Headless: true})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}

	if c.DebugPort == "" {
		t.Error("디버깅 포트가 비어 있음")
	}
	if !strings.HasPrefix(c.WebSocketURL, "ws://127.0.0.1:") {
		t.Errorf("WebSocketURL = %q", c.WebSocketURL)
	}
	if !strings.Contains(c.WebSocketURL, "/devtools/browser/") {
		t.Errorf("브라우저 엔드포인트가 아님: %q", c.WebSocketURL)
	}

	if err := c.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

// TestCloseRemovesTempProfile은 임시 프로필이 실제로 사라지는지 확인합니다.
//
// 곧바로 Kill하면 렌더러 같은 자식 프로세스가 살아남아 프로필 디렉터리를
// 다시 만들어 버립니다. 그래서 임시 디렉터리가 쌓이는 문제가 있었습니다.
func TestCloseRemovesTempProfile(t *testing.T) {
	exe := requireChrome(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{ExecPath: exe, Headless: true})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	dir := c.userDir
	if dir == "" {
		t.Fatal("임시 프로필 경로가 비어 있음")
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("기동 중인데 프로필이 없음: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("Close 후에도 프로필이 남음: %s", dir)
	}
}

// TestCloseKeepsSuppliedProfile은 호출자가 준 프로필은 지우지 않는지 봅니다.
// 세션 간 쿠키·기록을 유지하려면 이 디렉터리가 살아남아야 합니다.
func TestCloseKeepsSuppliedProfile(t *testing.T) {
	exe := requireChrome(t)
	dir := t.TempDir()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{ExecPath: exe, Headless: true, UserDataDir: dir})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("호출자가 준 프로필이 지워짐: %v", err)
	}
}

func TestCloseIsIdempotent(t *testing.T) {
	exe := requireChrome(t)

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{ExecPath: exe, Headless: true})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Fatalf("첫 Close: %v", err)
	}
	if err := c.Close(); err != nil {
		t.Errorf("두 번째 Close: %v", err)
	}
}

func TestFindExecutableHonorsEnv(t *testing.T) {
	t.Setenv("UNKONGNOWN_CHROME", "/definitely/not/here")
	if _, err := FindExecutable(); err == nil {
		t.Error("없는 경로를 지정했는데 오류가 없음")
	}

	// 실제 경로를 주면 그대로 돌려줘야 합니다.
	real, err := exeForEnvTest()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}
	t.Setenv("UNKONGNOWN_CHROME", real)
	got, err := FindExecutable()
	if err != nil {
		t.Fatalf("FindExecutable: %v", err)
	}
	if got != real {
		t.Errorf("FindExecutable = %q, want %q", got, real)
	}
}

// exeForEnvTest는 환경변수를 비운 상태에서 실행 파일을 찾습니다.
func exeForEnvTest() (string, error) {
	saved := os.Getenv("UNKONGNOWN_CHROME")
	_ = os.Unsetenv("UNKONGNOWN_CHROME")
	defer func() { _ = os.Setenv("UNKONGNOWN_CHROME", saved) }()
	return FindExecutable()
}
