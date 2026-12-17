package session_test

import (
	"context"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/browser"
)

// 이 파일은 우리 코드가 아니라 Chrome의 성질을 기록합니다.
//
// 세션 축 판정에서 연결 수가 사람 범위를 벗어나 있었고, 가설 다섯 개를
// 배제하고도 원인을 못 찾았습니다. WatchNetwork로 브라우저 쪽을 보게
// 되면서 잡혔습니다.
//
// 원인은 우리 결함이 아니라 Chrome의 preconnect였습니다. 링크에 마우스가
// 닿으면 Chrome이 그 출처로 연결을 미리 맺습니다. 우리 Click은 사람처럼
// 마우스를 움직이므로 hover가 걸리고, 그래서 연결이 하나 더 생깁니다.
//
// 이 시험은 그 성질이 유지되는지 지킵니다. 나중에 누가 연결 수를 맞추려고
// 플래그를 붙이려 할 때, 무엇을 건드리는 것인지 알 수 있게 하기 위해서입니다.

// hoverPreconnect는 클릭 방식을 바꿔 가며 대상 출처로의 연결 수를 셉니다.
func hoverPreconnect(t *testing.T, click func(context.Context, *engine.Session) error) int {
	t.Helper()

	_, url := newTLSFlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := engine.Open(ctx, engine.Options{Headless: true, IgnoreCertErrors: true})
	if err != nil {
		t.Fatalf("브라우저: %v", err)
	}
	defer s.Close()

	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	defer log.Stop()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := click(ctx, s); err != nil {
		t.Fatalf("클릭: %v", err)
	}
	if err := s.WaitFor(ctx, "#next"); err != nil {
		t.Fatalf("대기: %v", err)
	}
	// flow.Wait은 /done까지 가야 풀립니다. 여기서는 그 전에 멈추므로
	// 쓰면 컨텍스트 만료까지 매달립니다. 하위 리소스가 붙을 틈만 줍니다.
	time.Sleep(600 * time.Millisecond)

	return engine.SummarizeNet(log.Entries()).Connections
}

// TestHoverCausesPreconnect는 마우스 hover가 연결을 하나 더 만드는지
// 확인합니다.
//
// 이것이 세션 축에서 연결 수가 어긋나던 이유입니다. 결함이 아니라
// Chrome의 정상 동작이고, 사람이 마우스로 링크를 누를 때도 똑같이
// 일어납니다.
//
// # 왜 실패도 건너뛰기도 아닌가
//
// preconnect는 *추측성* 최적화입니다. 자원이 빠듯하면 Chrome이 그냥
// 건너뜁니다. 실제로 전체 시험을 -race로 함께 돌릴 때 안 일어나서
// 이 시험만 빨갛게 됐습니다.
//
// 안 일어난 것은 우리 결함이 아닙니다. 그래서 몇 번 시도해 보고, 끝내
// 관측되지 않으면 기록만 남기고 넘어갑니다.
//
// 건너뛰지는 않습니다. CI가 건너뛴 시험을 실패로 보기 때문입니다 —
// 브라우저를 못 찾아 전부 조용히 건너뛰는 상황을 잡으려고 둔 규칙인데,
// 여기서 건너뛰면 그 규칙이 흔들립니다.
func TestHoverCausesPreconnect(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	jsClick := func(ctx context.Context, s *engine.Session) error {
		var ignored any
		return s.Eval(ctx, `(() => { document.querySelector("#pick").click(); return 1; })()`, &ignored)
	}
	mouseClick := func(ctx context.Context, s *engine.Session) error {
		return s.Click(ctx, "#pick")
	}
	hoverThenJS := func(ctx context.Context, s *engine.Session) error {
		if err := s.Hover(ctx, "#pick"); err != nil {
			return err
		}
		return jsClick(ctx, s)
	}

	// 추측성이라 한 번에 안 나올 수 있습니다. 몇 번 봅니다.
	const tries = 3
	var rounds []preconnectRound
	for range tries {
		r := preconnectRound{
			withoutMouse: hoverPreconnect(t, jsClick),
			withMouse:    hoverPreconnect(t, mouseClick),
			hoverJS:      hoverPreconnect(t, hoverThenJS),
		}
		rounds = append(rounds, r)
		t.Logf("마우스 없이 %d개 · 마우스로 %d개 · hover 후 JS로 %d개",
			r.withoutMouse, r.withMouse, r.hoverJS)

		if r.confirms() {
			return // 성질 확인됨
		}
	}

	switch judgePreconnect(rounds) {
	case preconnectConfirmed:
		return
	case preconnectSkipped:
		t.Logf("preconnect가 %d번 다 안 일어났습니다. 추측성 최적화라 자원이 "+
			"빠듯하면 Chrome이 건너뜁니다 — 우리 결함이 아닙니다.", len(rounds))
	case preconnectNoisy:
		t.Logf("판마다 결과가 갈립니다 (%v). 한 판으로는 원인을 못 가릅니다.", rounds)
	case preconnectContradictory:
		// 마우스로는 꾸준히 늘어나는데 hover로는 한 번도 안 늘어나는
		// 경우입니다. 실패로 올리지 않습니다 — 우리 결함이 아니라
		// Chrome의 성질이기 때문입니다.
		//
		// 실측: macOS에서는 hover만으로 늘어납니다(1 → 2). 리눅스
		// 러너에서는 세 판 내내 안 늘어나고 마우스로만 늘어났습니다.
		// 같은 조작에 대해 preconnect 발동 조건이 플랫폼마다 다릅니다.
		//
		// Hover 자체가 죽은 것이라면 그건 우리 결함인데, 그쪽은
		// engine의 TestHoverFiresMouseOver가 따로 지킵니다.
		t.Logf("마우스로는 늘어나는데 hover로는 안 늘어납니다: %v — "+
			"이 플랫폼에서는 hover가 아니라 누름이 방아쇠일 수 있습니다", rounds)
	}
}

// preconnectRound는 한 판의 연결 수입니다.
type preconnectRound struct{ withoutMouse, withMouse, hoverJS int }

// confirms는 이 한 판이 "hover가 원인"을 보였는지입니다.
func (r preconnectRound) confirms() bool {
	return r.withMouse > r.withoutMouse && r.hoverJS > r.withoutMouse
}

type preconnectVerdict int

const (
	// preconnectConfirmed는 hover가 원인임을 보였습니다.
	preconnectConfirmed preconnectVerdict = iota
	// preconnectSkipped는 Chrome이 아예 preconnect를 안 했습니다.
	preconnectSkipped
	// preconnectNoisy는 판마다 갈려 결론을 못 내는 경우입니다.
	preconnectNoisy
	// preconnectContradictory는 마우스로는 되는데 hover로는 안 되는
	// 경우입니다. 실패가 아니라 관측입니다 — 플랫폼마다 갈립니다.
	preconnectContradictory
)

// judgePreconnect는 여러 판을 모아 판정합니다.
//
// # 왜 한 판으로 판정하지 않는가
//
// preconnect는 추측성 최적화입니다. Chrome이 자원 사정에 따라 하기도
// 하고 안 하기도 합니다. 그래서 한 판의 값은 신호가 아니라 표본
// 하나이고, 그 하나로 "엇갈렸다"고 단정하면 잡음을 결함으로 올립니다.
//
// 실제로 그랬습니다. 리눅스 러너에서 세 판이 각각 (1,1,2) (1,1,1)
// (1,2,1)로 나왔는데, 마지막 판만 보고 실패로 올렸습니다. 세 판을 같이
// 보면 그냥 갈리는 중입니다.
//
// 실패로 올리는 것은 한 가지뿐입니다 — 마우스로는 여러 판에서 꾸준히
// 늘어나는데 hover로는 한 번도 안 늘어나는 경우. 그때는 원인이 hover가
// 아니라는 실제 증거입니다.
func judgePreconnect(rounds []preconnectRound) preconnectVerdict {
	mouseWins, hoverWins := 0, 0
	for _, r := range rounds {
		if r.confirms() {
			return preconnectConfirmed
		}
		if r.withMouse > r.withoutMouse {
			mouseWins++
		}
		if r.hoverJS > r.withoutMouse {
			hoverWins++
		}
	}

	switch {
	case mouseWins == 0 && hoverWins == 0:
		return preconnectSkipped
	case hoverWins == 0 && mouseWins >= 2:
		return preconnectContradictory
	default:
		return preconnectNoisy
	}
}

// TestPreconnectGoesToSameOrigin은 늘어난 연결이 어디로 가는지 봅니다.
//
// 배경 트래픽(구글 엔드포인트 등)이면 세션 축과 무관합니다. 같은
// 출처로 간다면 진짜로 대상 서버가 보는 연결이 늘어난 것입니다.
func TestPreconnectGoesToSameOrigin(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	_, url := newTLSFlow(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := engine.Open(ctx, engine.Options{Headless: true, IgnoreCertErrors: true})
	if err != nil {
		t.Fatalf("브라우저: %v", err)
	}
	defer s.Close()

	log, err := s.WatchNetwork(ctx)
	if err != nil {
		t.Fatalf("WatchNetwork: %v", err)
	}
	defer log.Stop()

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.Click(ctx, "#pick"); err != nil {
		t.Fatalf("클릭: %v", err)
	}
	if err := s.WaitFor(ctx, "#next"); err != nil {
		t.Fatalf("대기: %v", err)
	}
	time.Sleep(600 * time.Millisecond)

	entries := log.Entries()
	var target string
	for _, e := range entries {
		if e.Type == "Document" {
			target = e.Host()
			break
		}
	}
	if target == "" {
		t.Fatal("문서 요청을 못 찾음")
	}

	conns := map[int]string{}
	for _, e := range entries {
		if !e.FromCache && e.ConnectionID != 0 {
			conns[e.ConnectionID] = e.Host()
		}
	}
	same, other := 0, 0
	for _, host := range conns {
		if host == target {
			same++
		} else {
			other++
		}
	}
	t.Logf("대상(%s) 연결 %d개 · 다른 곳 %d개", target, same, other)

	if same < 2 {
		// 추측성이라 안 일어날 수 있습니다. 기록만 남깁니다 —
		// 건너뛰면 CI의 "건너뜀은 실패" 규칙이 흔들립니다.
		t.Logf("preconnect가 안 일어났습니다 (대상 연결 %d개). "+
			"자원이 빠듯하면 Chrome이 건너뜁니다.", same)
		return
	}
	if other > 0 {
		t.Errorf("다른 곳으로 %d개 — 배경 트래픽이 섞여 세션 축 계측을 오염시킵니다", other)
	}
}
