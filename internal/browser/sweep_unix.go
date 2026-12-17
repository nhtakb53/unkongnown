//go:build !windows

package browser

import (
	"context"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// sweepProfile은 우리 임시 프로필을 쥔 채 남은 프로세스를 끝냅니다.
//
// Chrome은 기동하면서 스스로를 fork합니다. macOS에서 그 자식이 잠금을
// 기다리며 멈춘 것을 실측했습니다. 본체는 자식을 기다리느라 CDP를 못 열고
// 본체를 끝내도 자식은 부모 없이 남습니다.
//
// 프로세스 그룹째 끝내지 않습니다. 그룹을 따로 만들면 터미널의 Ctrl+C가
// Chrome에 닿지 않습니다. 그러면 우리가 죽을 때 멀쩡한 브라우저가 남습니다.
//
// 대신 명령줄에서 프로필 경로를 찾습니다. 임시 프로필의 이름은 기동마다
// 새로 뽑으므로 같은 경로를 쥔 것은 우리가 띄운 것뿐입니다. 호출자가 준
// 프로필에는 쓰면 안 됩니다. 사람이 연 브라우저가 쓰고 있을 수 있습니다.
func sweepProfile(userDir string) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, "ps", "-axww", "-o", "pid=", "-o", "command=").Output()
	if err != nil {
		return // ps가 없는 환경입니다. 못 치우는 것이 기동 오류를 가리면 안 됩니다.
	}
	for _, pid := range pidsHolding(string(out), userDir) {
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}
}

// pidsHolding은 ps 출력에서 주어진 프로필로 띄운 프로세스를 고릅니다.
//
// 인자가 통째로 같아야 합니다. 앞부분만 보면 이름이 더 긴 남의 프로필까지
// 걸립니다.
func pidsHolding(ps, userDir string) []int {
	want := " --user-data-dir=" + userDir + " "

	var pids []int
	for line := range strings.Lines(ps) {
		num, cmd, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || !strings.Contains(" "+cmd+" ", want) {
			continue
		}
		if pid, err := strconv.Atoi(num); err == nil && pid > 1 {
			pids = append(pids, pid)
		}
	}
	return pids
}
