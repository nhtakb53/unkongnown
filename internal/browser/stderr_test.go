package browser

import (
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

// 꼬리 버퍼와 오류 메시지 조립.
//
// 이 두 가지가 맞아야 기동 실패가 이유를 말합니다. 조용히 비면 우리는
// 다시 "파일이 없다"만 보게 됩니다.

func TestTailBufferKeepsOnlyTheTail(t *testing.T) {
	b := &tailBuffer{max: 10}
	for _, s := range []string{"0123456789", "abcde"} {
		if _, err := io.WriteString(b, s); err != nil {
			t.Fatalf("Write: %v", err)
		}
	}
	if got, want := b.String(), "56789abcde"; got != want {
		t.Errorf("꼬리 = %q, want %q", got, want)
	}
}

func TestTailBufferBoundsASingleHugeWrite(t *testing.T) {
	// 한 번에 max보다 큰 것이 들어와도 자라면 안 됩니다. Chrome은
	// 크래시 덤프를 한 덩어리로 뱉기도 합니다.
	b := &tailBuffer{max: 16}
	if _, err := io.WriteString(b, strings.Repeat("x", 1<<20)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := len(b.String()); got != 16 {
		t.Errorf("한 번의 큰 쓰기 뒤 길이 = %d, want 16", got)
	}
}

func TestTailBufferReportsFullWrite(t *testing.T) {
	// 버린 바이트를 뺀 값을 돌려주면 io.Copy가 ErrShortWrite로 봅니다.
	// 그러면 Chrome이 조금만 떠들어도 수집이 거기서 끊깁니다.
	b := &tailBuffer{max: 4}
	n, err := b.Write([]byte("0123456789"))
	if err != nil {
		t.Fatalf("Write: %v", err)
	}
	if n != 10 {
		t.Errorf("Write가 %d를 돌려줌, want 10 (넘겨받은 전부)", n)
	}
}

func TestTailBufferWithoutMaxStillBounds(t *testing.T) {
	// max를 안 정한 채 쓰면 기본값으로 막습니다. 0을 그대로 믿으면
	// 전부 버리거나 무한히 자랍니다 — 둘 다 틀립니다.
	b := &tailBuffer{}
	if _, err := io.WriteString(b, strings.Repeat("y", stderrTailBytes*3)); err != nil {
		t.Fatalf("Write: %v", err)
	}
	if got := len(b.String()); got != stderrTailBytes {
		t.Errorf("길이 = %d, want %d", got, stderrTailBytes)
	}
}

func TestLastLines(t *testing.T) {
	cases := []struct {
		name string
		in   string
		n    int
		want []string
	}{
		{"빈 문자열", "", 3, nil},
		{"공백뿐", "  \n\n \t ", 3, nil},
		{"한 줄", "하나", 3, []string{"하나"}},
		{"n보다 적음", "가\n나", 3, []string{"가", "나"}},
		{"n보다 많음", "가\n나\n다\n라", 2, []string{"다", "라"}},
		{"빈 줄은 버림", "가\n\n\n나", 3, []string{"가", "나"}},
		{"CRLF", "가\r\n나\r\n", 3, []string{"가", "나"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := lastLines(tc.in, tc.n)
			if len(got) != len(tc.want) {
				t.Fatalf("lastLines(%q, %d) = %q, want %q", tc.in, tc.n, got, tc.want)
			}
			for i := range got {
				if got[i] != tc.want[i] {
					t.Errorf("[%d] = %q, want %q", i, got[i], tc.want[i])
				}
			}
		})
	}
}

func TestStderrHintQuotesChrome(t *testing.T) {
	c := &Chrome{stderr: &tailBuffer{max: stderrTailBytes}}
	io.WriteString(c.stderr, "Failed to move to new namespace: errno = Operation not permitted\n")

	hint := c.stderrHint()
	if !strings.Contains(hint, "Operation not permitted") {
		t.Errorf("Chrome이 한 말이 안 들어감:\n%s", hint)
	}
}

func TestStderrHintSaysWhenChromeWasSilent(t *testing.T) {
	// 아무 말이 없었다는 것도 정보입니다. 그때는 실행 파일이나 인자를
	// 의심할 자리이지, 러너 설정을 뒤질 자리가 아닙니다.
	hint := (&Chrome{}).stderrHint()
	if !strings.Contains(hint, "아무 말도") {
		t.Errorf("조용했다는 말이 없음: %q", hint)
	}
}

func TestStderrHintTrimsToLastLines(t *testing.T) {
	// 전부 붙이면 진짜 원인이 무해한 경고에 묻힙니다.
	c := &Chrome{stderr: &tailBuffer{max: stderrTailBytes}}
	for i := range stderrHintLines * 3 {
		io.WriteString(c.stderr, "줄"+string(rune('가'+i))+"\n")
	}
	if got := strings.Count(c.stderrHint(), "\n  "); got != stderrHintLines {
		t.Errorf("붙은 줄 수 = %d, want %d", got, stderrHintLines)
	}
}

func TestStderrTailOnNilChrome(t *testing.T) {
	// 기동에 실패하면 호출자가 쥔 것이 nil입니다. 거기서 죽으면 안 됩니다.
	var c *Chrome
	if got := c.StderrTail(); got != "" {
		t.Errorf("nil Chrome이 %q를 돌려줌", got)
	}
}

// 닫을 때 남은 것을 마저 읽는가.
//
// 고장 주입에서 이 두 가지를 아무 시험도 못 잡았습니다. 읽기 끝을 먼저
// 닫는 판본이 그대로 통과했습니다 — 부하가 없으면 읽는 고루틴이 이미
// 다 읽어 둔 뒤라서, 순서가 틀려도 결과가 같아 보였기 때문입니다.
//
// 그래서 고루틴을 붙잡아 둡니다. 첫 쓰기에서 멈춰 세우면 "아직 안 읽은
// 상태"를 확실히 만들 수 있고, 그때 닫아 봐야 순서가 드러납니다.

// blockingWriter는 첫 쓰기에서 멈춰 서서 풀어 줄 때까지 기다립니다.
type blockingWriter struct {
	once    sync.Once
	hit     chan struct{}
	release chan struct{}
}

func newBlockingWriter() *blockingWriter {
	return &blockingWriter{hit: make(chan struct{}), release: make(chan struct{})}
}

func (w *blockingWriter) Write(p []byte) (int, error) {
	w.once.Do(func() {
		close(w.hit)
		<-w.release
	})
	return len(p), nil
}

// heldReader는 표준 에러를 읽다 첫 쓰기에서 멈춘 Chrome을 만듭니다.
//
// 파이프에는 아직 안 읽힌 last가 남아 있고, 쓰기 끝은 닫혀 있습니다
// (= 자식이 이미 죽은 상황).
func heldReader(t *testing.T, first, last string) (*Chrome, *blockingWriter) {
	t.Helper()

	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("파이프: %v", err)
	}
	w := newBlockingWriter()
	c := &Chrome{}
	c.readStderr(pr, w)

	if _, err := io.WriteString(pw, first); err != nil {
		t.Fatalf("첫 덩어리 쓰기: %v", err)
	}
	<-w.hit // 고루틴이 첫 쓰기에서 멈춘 것이 확실해졌습니다

	if _, err := io.WriteString(pw, last); err != nil {
		t.Fatalf("나머지 쓰기: %v", err)
	}
	_ = pw.Close()

	return c, w
}

func TestStopLoggingDrainsWhatIsLeftInThePipe(t *testing.T) {
	c, w := heldReader(t, "첫줄\n", "마지막말\n")

	done := make(chan struct{})
	go func() { defer close(done); c.stopLogging() }()

	close(w.release)
	<-done

	if !strings.Contains(c.StderrTail(), "마지막말") {
		t.Errorf("닫으면서 파이프에 남은 것을 버렸습니다: %q", c.StderrTail())
	}
}

func TestCloseWaitsForTheReader(t *testing.T) {
	// Close가 기다리지 않으면, 그 직후에 읽는 stderrHint는 반쪽짜리를
	// 봅니다. 기동 실패 오류에서 이유가 사라지는 경로입니다.
	c, w := heldReader(t, "첫줄\n", "마지막말\n")

	done := make(chan struct{})
	go func() { defer close(done); _ = c.Close() }()

	select {
	case <-done:
		t.Fatal("표준 에러를 아직 읽는 중인데 Close가 돌아왔습니다")
	case <-time.After(200 * time.Millisecond):
	}

	close(w.release)
	<-done

	if !strings.Contains(c.StderrTail(), "마지막말") {
		t.Errorf("Close 뒤에도 마지막 말이 없습니다: %q", c.StderrTail())
	}
}

func TestStopLoggingGivesUpOnAWriterThatNeverCloses(t *testing.T) {
	// 손자 프로세스가 쓰기 끝을 물고 안 놓으면 EOF가 영영 안 옵니다.
	// 그때까지 기다리면 Close가 멈춥니다.
	pr, pw, err := os.Pipe()
	if err != nil {
		t.Fatalf("파이프: %v", err)
	}
	defer pw.Close() // 일부러 닫지 않은 채로 둡니다

	c := &Chrome{}
	c.readStderr(pr, nil)

	done := make(chan struct{})
	go func() { defer close(done); c.stopLogging() }()

	select {
	case <-done:
	case <-time.After(logDrainGrace + 5*time.Second):
		t.Fatal("쓰기 끝이 안 닫히자 stopLogging이 영영 안 돌아옵니다")
	}
}
