//go:build !windows

package browser

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// 기동 실패가 이유를 말하는지, 가짜 Chrome으로 확인합니다.
//
// 진짜 Chrome으로는 이걸 못 잽니다. 여기서는 잘 뜨기 때문입니다. 실패는
// 러너에서만 났고 그때 우리는 이유를 못 봤습니다. 그 상황을 손으로
// 만들어야 다음번에 보인다는 것을 증명할 수 있습니다.

// launchFake는 주어진 셸 조각을 Chrome 대신 실행하고, 반드시 실패한
// 오류를 돌려줍니다.
//
// 실행 파일로 /bin/sh를 씁니다. 처음에는 임시 디렉터리에 스크립트를 써서
// 그것을 실행했는데, macOS에서 갓 쓴 파일의 첫 실행이 간헐적으로
// 불발했습니다. 시험이 부하에 따라 갈리는 원인이 거기였습니다. 이미
// 있는 바이너리를 부르면 그 변수가 사라집니다.
//
// ExtraArgs가 앞에 붙으므로 "sh -c <조각> --remote-debugging-port=0 …"이
// 되고, 뒤의 것들은 위치 인자로 밀려 무시됩니다.
func launchFake(t *testing.T, script string) error {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{
		ExecPath:       "/bin/sh",
		ExtraArgs:      []string{"-c", script},
		StartupTimeout: 300 * time.Millisecond,
	})
	if err == nil {
		_ = c.Close()
		t.Fatal("가짜 Chrome인데 기동이 성공했습니다. 이 시험이 아무것도 안 잽니다")
	}
	return err
}

func TestLaunchFailureQuotesChromeStderr(t *testing.T) {
	// 러너에서 실제로 났던 실패입니다. 이 문장이 오류에 없으면 우리는
	// 또 로그를 내려받아 뒤져야 합니다.
	const said = "Failed to move to new namespace: errno = Operation not permitted"

	err := launchFake(t, "echo '"+said+"' >&2\nexit 1\n")

	if !strings.Contains(err.Error(), said) {
		t.Errorf("Chrome이 한 말이 오류에 없습니다:\n%v", err)
	}
	// 원래 증상도 함께 남아야 합니다. 이유만 있고 증상이 없으면
	// 어느 단계에서 죽었는지 알 수 없습니다.
	if !strings.Contains(err.Error(), "CDP 엔드포인트") {
		t.Errorf("원래 증상이 사라졌습니다:\n%v", err)
	}
}

func TestLaunchFailureSaysWhenChromeWasSilent(t *testing.T) {
	err := launchFake(t, "exit 1\n")

	if !strings.Contains(err.Error(), "아무 말도") {
		t.Errorf("조용했다는 사실이 안 남았습니다:\n%v", err)
	}
}

func TestLaunchFailureTrimsChatter(t *testing.T) {
	// Chrome은 기동할 때 무해한 경고를 여럿 뱉습니다. 전부 붙이면
	// 진짜 원인이 묻힙니다.
	err := launchFake(t, "i=0; while [ $i -lt 100 ]; do echo \"경고 $i\" >&2; i=$((i+1)); done\nexit 1\n")

	if got := strings.Count(err.Error(), "\n  "); got != stderrHintLines {
		t.Errorf("붙은 줄 수 = %d, want %d:\n%v", got, stderrHintLines, err)
	}
	if !strings.Contains(err.Error(), "경고 99") {
		t.Errorf("마지막 줄이 아니라 첫 줄을 붙였습니다:\n%v", err)
	}
}

func TestLaunchFailureCleansUpProfile(t *testing.T) {
	// 실패해도 임시 프로필은 지워야 합니다. 러너에서 155번 실패하면
	// 155개가 남습니다.
	dir := t.TempDir()
	before, _ := os.ReadDir(dir)

	t.Setenv("TMPDIR", dir)
	_ = launchFake(t, "exit 1\n")

	after, _ := os.ReadDir(dir)
	for _, e := range after {
		if strings.HasPrefix(e.Name(), "unkongnown-profile-") {
			t.Errorf("실패 뒤에 프로필이 남음: %s", e.Name())
		}
	}
	_ = before
}

func TestLaunchFailureDoesNotWaitForTheDrainGrace(t *testing.T) {
	// 자식이 죽었으면 EOF가 즉시 와야 합니다. 부모가 쓰기 끝을 계속
	// 쥐고 있으면 안 오고, 그러면 닫을 때마다 유예 시간을 통째로
	// 물어냅니다. 결과는 맞는데 세션마다 몇 초씩 느려집니다.
	//
	// 실제로 그 줄이 사라진 채로 한동안 돌았고, 증상이 "조금 느리다"
	// 뿐이라 어떤 시험도 알려주지 않았습니다.
	const startup = 300 * time.Millisecond

	start := time.Now()
	_ = launchFake(t, "echo 뭔가 >&2\nexit 1\n")
	took := time.Since(start)

	t.Logf("기동 실패까지 %v (기동 대기 %v, 배수 유예 %v)", took, startup, logDrainGrace)

	if took >= startup+logDrainGrace {
		t.Errorf("배수 유예를 통째로 기다렸습니다 (%v). EOF가 안 오고 있습니다", took)
	}
}

func TestLaunchFailureLeavesNoReaderGoroutine(t *testing.T) {
	// 표준 에러를 읽는 고루틴이 남으면 기동 실패마다 하나씩 쌓입니다.
	settle := func() int {
		for range 10 {
			runtime.GC()
			time.Sleep(20 * time.Millisecond)
		}
		return runtime.NumGoroutine()
	}
	before := settle()

	const rounds = 10
	for range rounds {
		_ = launchFake(t, "echo 뭔가 >&2\nexit 1\n")
	}

	after := settle()
	t.Logf("goroutine %d → %d (%d회 반복)", before, after, rounds)

	if grew := after - before; grew >= rounds {
		t.Errorf("기동 실패 %d회에 goroutine이 %d개 늘어남: 실패당 누수", rounds, grew)
	}
}

func TestStderrAlsoGoesToOptionsWriter(t *testing.T) {
	// Stderr를 준 호출자는 실시간으로도 봐야 합니다. 꼬리만 남기고
	// 흘려보내지 않으면 그 옵션이 조용히 죽습니다.
	var seen strings.Builder

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()

	c, err := Launch(ctx, Options{
		ExecPath:       "/bin/sh",
		ExtraArgs:      []string{"-c", "echo 흘러가야_함 >&2\nexit 1\n"},
		StartupTimeout: 300 * time.Millisecond,
		Stderr:         &seen,
	})
	if err == nil {
		_ = c.Close()
		t.Fatal("가짜 Chrome인데 기동이 성공함")
	}

	if !strings.Contains(seen.String(), "흘러가야_함") {
		t.Errorf("Options.Stderr로 안 흘렀습니다: %q", seen.String())
	}
}

func TestLaunchFailureLeavesNoForkedChild(t *testing.T) {
	// 실제로 남았습니다. Chrome이 기동 중에 fork한 자식이 멈춰 있었고
	// 본체를 끝낸 뒤에도 몇 분째 살아 있었습니다.
	//
	// 서브셸은 exec 없이 fork만 하므로 부모의 명령줄을 그대로 물려받습니다.
	// 그때 본 자식과 같은 모양입니다.
	pidFile := filepath.Join(t.TempDir(), "child")

	start := time.Now()
	_ = launchFake(t, "(while :; do sleep 0.1; done) &\necho $! > '"+pidFile+"'\nwait\n")
	took := time.Since(start)

	raw, err := os.ReadFile(pidFile)
	if err != nil {
		t.Fatalf("자식이 안 떴습니다. 이 시험이 아무것도 안 잽니다: %v", err)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(raw)))
	if err != nil {
		t.Fatalf("자식 PID: %v", err)
	}

	alive := func() bool { return syscall.Kill(pid, 0) == nil }
	for range 20 {
		if !alive() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if alive() {
		_ = syscall.Kill(pid, syscall.SIGKILL)
		t.Errorf("기동에 실패했는데 자식(%d)이 남았습니다", pid)
	}
	if took >= logDrainGrace {
		t.Errorf("배수 유예를 통째로 기다렸습니다 (%v). 자식이 표준 에러를 쥐고 있습니다", took)
	}
}

func TestPidsHoldingMatchesOnlyOurProfile(t *testing.T) {
	const ps = `    1 /sbin/launchd
  101 /opt/chrome --headless=new --user-data-dir=/tmp/unkongnown-profile-12 --no-first-run
  102 /opt/chrome --type=renderer --user-data-dir=/tmp/unkongnown-profile-12
  103 /opt/chrome --user-data-dir=/tmp/unkongnown-profile-123 --no-first-run
  104 /opt/chrome
  105 vim /tmp/unkongnown-profile-12/notes
`
	got := pidsHolding(ps, "/tmp/unkongnown-profile-12")
	if want := []int{101, 102}; !slices.Equal(got, want) {
		t.Errorf("고른 것 = %v, want %v", got, want)
	}
}
