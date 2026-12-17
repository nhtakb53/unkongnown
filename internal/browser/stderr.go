package browser

import (
	"fmt"
	"io"
	"os"
	"strings"
	"sync"
	"time"
)

// Chrome이 죽으면서 남기는 말을 붙잡아 두는 곳입니다.
//
// # 왜 필요한가
//
// 기동 실패는 우리 쪽에서 보면 늘 같은 모습입니다. "기다렸는데
// DevToolsActivePort가 안 생겼다." 하지만 그 한 문장에는 원인이 없습니다.
// 샌드박스가 막혔는지, 화면이 없는지, 플래그가 틀렸는지 구분이 안 됩니다.
//
// Chrome은 그 이유를 표준 에러에 적고 갑니다. 그것을 버리면 남는 것은
// 파일 이름뿐입니다.

const (
	// stderrTailBytes는 붙잡아 둘 마지막 분량입니다.
	//
	// Chrome은 정상 동작 중에도 표준 에러에 계속 씁니다. 전부 들고 있으면
	// 오래 도는 세션에서 메모리가 자랍니다. 기동 실패를 설명하는 데
	// 필요한 것은 마지막 몇 줄뿐입니다.
	stderrTailBytes = 8 << 10

	// logDrainGrace는 EOF를 기다려 줄 시간입니다.
	//
	// 정상적으로는 프로세스가 죽는 즉시 EOF가 오므로 쓰이지 않습니다.
	// 손자 프로세스가 쓰기 끝을 물고 안 놓을 때만 여기까지 옵니다.
	logDrainGrace = 2 * time.Second

	// stderrHintLines는 오류 메시지에 붙일 줄 수입니다.
	//
	// 전부 붙이면 진짜 원인이 잡음에 묻힙니다. Chrome은 기동 때
	// 무해한 경고를 여럿 뱉습니다.
	stderrHintLines = 8
)

// readStderr는 파이프를 읽어 꼬리를 모으는 고루틴을 띄웁니다.
//
// also가 nil이 아니면 그쪽으로도 흘립니다.
func (c *Chrome) readStderr(pr *os.File, also io.Writer) {
	c.stderr = &tailBuffer{max: stderrTailBytes}
	c.logDone = make(chan struct{})
	c.stopReading = sync.OnceFunc(func() { _ = pr.Close() })

	var dst io.Writer = c.stderr
	if also != nil {
		dst = io.MultiWriter(c.stderr, also)
	}

	go func() {
		defer close(c.logDone)
		defer c.stopReading()
		_, _ = io.Copy(dst, pr)
	}()
}

// stopLogging은 표준 에러를 읽던 고루틴이 끝나기를 기다립니다.
//
// # 순서가 전부입니다
//
// 읽기 끝을 먼저 닫으면 파이프에 남아 있던 것이 그대로 버려집니다.
// 그리고 Chrome이 죽으면서 남긴 마지막 말이 바로 거기 있습니다.
//
// 실제로 그렇게 짰다가 시험이 부하에 따라 갈렸습니다. 혼자 돌리면
// 통과하고 같이 돌리면 이유가 통째로 사라졌습니다. 읽는 고루틴이
// 아직 깨어나기 전에 우리가 파이프를 닫아버린 것입니다. CI에서만
// 가끔 비는, 제일 나쁜 종류의 버그가 될 뻔했습니다.
//
// 그래서 EOF로 저절로 끝나기를 먼저 기다립니다. 프로세스가 죽으면
// 쓰기 끝이 닫히므로 남은 것을 다 읽고 곧바로 끝납니다. 다만 렌더러
// 같은 손자가 쓰기 끝을 물고 안 놓는 경우가 있어 무한정 기다리지는
// 않고, 그때만 읽기 끝을 닫아 깨웁니다.
func (c *Chrome) stopLogging() {
	if c.logDone == nil {
		return
	}
	select {
	case <-c.logDone:
		return
	case <-time.After(logDrainGrace):
	}
	if c.stopReading != nil {
		c.stopReading()
	}
	<-c.logDone
}

// StderrTail은 Chrome이 표준 에러에 남긴 마지막 분량입니다.
//
// 기동에 실패한 이유를 직접 들여다볼 때 씁니다.
func (c *Chrome) StderrTail() string {
	if c == nil || c.stderr == nil {
		return ""
	}
	return c.stderr.String()
}

// stderrHint는 기동 실패 오류 뒤에 붙일 Chrome의 마지막 말입니다.
//
// 아무 말도 없었다는 것 역시 정보입니다. 그 경우 Chrome은 기동조차 하지
// 않은 것이므로, 실행 파일이나 인자를 의심할 자리입니다.
func (c *Chrome) stderrHint() string {
	lines := lastLines(strings.TrimSpace(c.StderrTail()), stderrHintLines)
	if len(lines) == 0 {
		return "\nChrome은 표준 에러에 아무 말도 남기지 않았습니다."
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\nChrome이 남긴 말 (마지막 %d줄):", len(lines))
	for _, l := range lines {
		b.WriteString("\n  ")
		b.WriteString(l)
	}
	return b.String()
}

// lastLines는 마지막 n줄을 돌려줍니다. 빈 줄은 버립니다.
func lastLines(s string, n int) []string {
	if s == "" {
		return nil
	}
	var kept []string
	for _, l := range strings.Split(s, "\n") {
		if l = strings.TrimRight(l, "\r"); strings.TrimSpace(l) != "" {
			kept = append(kept, l)
		}
	}
	if len(kept) > n {
		kept = kept[len(kept)-n:]
	}
	return kept
}

// tailBuffer는 마지막 max바이트만 들고 있는 io.Writer입니다.
//
// 쓰는 쪽은 고루틴 하나지만 읽는 쪽은 그것을 기동한 쪽이라 잠급니다.
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	max := t.max
	if max <= 0 {
		max = stderrTailBytes
	}

	t.buf = append(t.buf, p...)
	if over := len(t.buf) - max; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	// 넘겨받은 만큼 다 받았다고 답해야 합니다. 실제로 버린 것이 있어도
	// io.Copy는 짧은 쓰기를 오류로 봅니다.
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
