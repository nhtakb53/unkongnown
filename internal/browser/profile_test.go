package browser

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestProfilePathIsStable(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	a, err := ProfilePath("기본")
	if err != nil {
		t.Fatalf("ProfilePath: %v", err)
	}
	b, err := ProfilePath("기본")
	if err != nil {
		t.Fatalf("ProfilePath: %v", err)
	}
	if a != b {
		t.Errorf("같은 이름인데 경로가 다름:\n  %s\n  %s", a, b)
	}
	if info, err := os.Stat(a); err != nil || !info.IsDir() {
		t.Errorf("디렉터리가 안 만들어짐: %v", err)
	}

	// 경로가 이름만으로 정해져야 합니다. 한 프로세스 안에서 두 번
	// 불러 같은 값이 나오는 것만으로는 부족합니다. PID처럼 프로세스마다
	// 달라지는 것이 섞여 있어도 그 검사는 통과합니다. 실행 사이에 프로필이
	// 이어지려면 경로가 이름만의 함수여야 합니다.
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	want := filepath.Join(base, "unkongnown", "profiles", "기본")
	if a != want {
		t.Errorf("경로가 예상과 다릅니다. 이름 외의 것이 섞였을 수 있습니다\n  실제: %s\n  기대: %s",
			a, want)
	}

	other, err := ProfilePath("다른것")
	if err != nil {
		t.Fatalf("ProfilePath: %v", err)
	}
	if other == a {
		t.Error("이름이 다른데 경로가 같음")
	}
}

// TestProfilePathRejectsTraversal은 이름이 경로를 벗어나지 못하게
// 막는지 봅니다. 이름이 그대로 경로가 되므로 막지 않으면 위험합니다.
func TestProfilePathRejectsTraversal(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	for _, bad := range []string{"", "  ", ".", "..", "..."} {
		if _, err := ProfilePath(bad); err == nil {
			t.Errorf("%q를 받아들임", bad)
		}
	}

	// 루트는 코드와 같은 방법으로 구해야 합니다. macOS의 UserCacheDir는
	// XDG_CACHE_HOME이 아니라 $HOME/Library/Caches를 씁니다.
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	root := filepath.Join(base, "unkongnown", "profiles")

	// 구분자가 든 이름은 거부가 아니라 치환입니다. 결과가 반드시 프로필
	// 루트 바로 아래의 한 칸이어야 합니다.
	for _, name := range []string{"../탈출", "a/b", `c\d`, "위:아래", "../../etc/passwd"} {
		got, err := ProfilePath(name)
		if err != nil {
			continue
		}
		// Clean으로 실제 상위 참조를 풀어 봅니다. ".._탈출" 같은 이름은
		// 점이 들어 있을 뿐 상위로 올라가지 않으므로 안전합니다.
		clean := filepath.Clean(got)
		if !strings.HasPrefix(clean, root+string(filepath.Separator)) {
			t.Errorf("%q가 루트를 벗어남: %s", name, clean)
			continue
		}
		rel := strings.TrimPrefix(clean, root+string(filepath.Separator))
		if strings.ContainsRune(rel, filepath.Separator) {
			t.Errorf("%q가 하위 경로를 만듦: %s", name, rel)
		}
	}
}

func TestForgetProfileRemovesIt(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("HOME", t.TempDir())

	dir, err := ProfilePath("버릴것")
	if err != nil {
		t.Fatalf("ProfilePath: %v", err)
	}
	if err := os.WriteFile(filepath.Join(dir, "흔적"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := ForgetProfile("버릴것"); err != nil {
		t.Fatalf("ForgetProfile: %v", err)
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Errorf("프로필이 남아 있음: %v", err)
	}
	// 없는 것을 지우는 것은 오류가 아닙니다.
	if err := ForgetProfile("버릴것"); err != nil {
		t.Errorf("두 번째 삭제에서 오류: %v", err)
	}
}

// TestRelaunchOnSameProfileWorks는 같은 프로필로 다시 뜰 수 있는지 봅니다.
//
// 지난 실행의 DevToolsActivePort가 남아 있으면 대기 루프가 그것을 즉시
// 읽고 죽은 포트를 돌려줍니다. 실측에서 프로필 재사용이 "connection
// refused"로 실패한 원인이 이것이었습니다.
func TestRelaunchOnSameProfileWorks(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	exe, err := FindExecutable()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	dir := filepath.Join(t.TempDir(), "프로필")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	var firstPort string
	for i := range 3 {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)

		c, err := Launch(ctx, Options{ExecPath: exe, Headless: true, UserDataDir: dir})
		if err != nil {
			cancel()
			t.Fatalf("%d회차 기동: %v", i+1, err)
		}
		if i == 0 {
			firstPort = c.DebugPort
		} else if c.DebugPort == firstPort {
			// 같은 포트가 나오면 지난 파일을 읽었다는 뜻입니다.
			// 포트 0을 줬으므로 매번 달라야 정상입니다.
			t.Errorf("%d회차 포트가 1회차와 같습니다(%s). 지난 파일을 읽은 것으로 보입니다",
				i+1, c.DebugPort)
		}
		if err := c.Close(); err != nil {
			t.Errorf("%d회차 종료: %v", i+1, err)
		}
		cancel()
	}
}

// TestRelaunchKeepsProfileContents는 재기동이 프로필을 지우지 않는지 봅니다.
// 지워 버리면 지속성이라는 말이 무색해집니다.
func TestRelaunchKeepsProfileContents(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	exe, err := FindExecutable()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	dir := filepath.Join(t.TempDir(), "프로필")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	launch := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		c, err := Launch(ctx, Options{ExecPath: exe, Headless: true, UserDataDir: dir})
		if err != nil {
			t.Fatalf("기동: %v", err)
		}
		_ = c.Close()
	}

	launch()
	marker := filepath.Join(dir, "우리흔적")
	if err := os.WriteFile(marker, []byte("남아야 함"), 0o644); err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadDir(dir)

	launch()

	if _, err := os.Stat(marker); err != nil {
		t.Errorf("재기동이 프로필 내용을 지움: %v", err)
	}
	after, _ := os.ReadDir(dir)
	if len(after) < len(before) {
		t.Errorf("항목이 줄었습니다: %d → %d", len(before), len(after))
	}
}

// TestStaleDevToolsPortIsRemoved는 지난 파일을 실제로 지우는지 봅니다.
func TestStaleDevToolsPortIsRemoved(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, devToolsPortFile)
	if err := os.WriteFile(file, []byte("9999\n/devtools/browser/낡음\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := removeStaleDevToolsPort(dir); err != nil {
		t.Fatalf("removeStaleDevToolsPort: %v", err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Errorf("파일이 남아 있음: %v", err)
	}
	// 없을 때 불러도 오류가 아니어야 합니다.
	if err := removeStaleDevToolsPort(dir); err != nil {
		t.Errorf("없는 파일에서 오류: %v", err)
	}
}
