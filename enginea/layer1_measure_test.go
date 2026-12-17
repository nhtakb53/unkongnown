package enginea

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/internal/probe"
)

// 1층(HTTP/2 프레임·헤더 순서) 실측입니다.
//
// 0층은 uTLS가 맞춰 줍니다. 1층은 golang.org/x/net/http2가 씁니다. 그것이
// Chrome과 얼마나 다른지는 재봐야 압니다 — Go의 http2는 Chrome을 흉내
// 내려고 만든 물건이 아닙니다.

type goldenH2 struct {
	Akamai            string   `json:"akamai"`
	PseudoHeaderOrder []string `json:"pseudo_header_order"`
	HeaderOrder       []string `json:"header_order"`
	WindowUpdate      uint32   `json:"window_update"`
	Settings          []struct {
		ID    uint16 `json:"id"`
		Name  string `json:"name"`
		Value uint32 `json:"value"`
	} `json:"settings"`
}

func loadGoldenH2(t *testing.T) goldenH2 {
	t.Helper()

	p, err := chromeGoldenPath()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatalf("골든을 읽지 못했습니다 (%s): %v", p, err)
	}
	var d struct {
		H2 goldenH2 `json:"http2"`
	}
	if err := json.Unmarshal(b, &d); err != nil {
		t.Fatalf("골든 읽기: %v", err)
	}
	if d.H2.Akamai == "" {
		t.Skip("골든에 h2 지문이 없습니다")
	}
	return d.H2
}

// captureOnce는 Engine A로 한 번 붙어 프로브가 본 것을 돌려줍니다.
func captureOnce(t *testing.T) *probe.Capture {
	t.Helper()

	got := make(chan *probe.Capture, 1)
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := probe.NewCapture(r, "enginea")
		if err != nil {
			http.Error(w, err.Error(), 500)
			return
		}
		select {
		case got <- c:
		default:
		}
		_, _ = w.Write([]byte("ok"))
	})

	_, url := newProbeServer(t, h)

	c := New(Options{InsecureSkipVerify: true, Timeout: 15 * time.Second})
	defer c.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	resp, err := c.Get(ctx, url)
	if err != nil {
		t.Fatalf("요청: %v", err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	select {
	case cap := <-got:
		return cap
	case <-time.After(5 * time.Second):
		t.Fatal("캡처가 오지 않음")
		return nil
	}
}

// TestMeasureLayer1AgainstGolden은 1층이 골든과 어디가 다른지 잽니다.
// 판정이 아니라 측정입니다 — 할 일 목록을 뽑는 것이 목적입니다.
func TestMeasureLayer1AgainstGolden(t *testing.T) {
	want := loadGoldenH2(t)
	cap := captureOnce(t)

	if cap.HTTP2 == nil {
		t.Fatal("h2 지문이 안 잡힘 — h2로 안 붙었을 수 있습니다")
	}
	got := cap.HTTP2

	t.Logf("골든 Akamai : %s", want.Akamai)
	t.Logf("실측 Akamai : %s", got.Akamai)
	if got.Akamai == want.Akamai {
		t.Log("★ Akamai 완전 일치")
	}
	t.Log(strings.Repeat("─", 78))

	// Akamai는 네 조각입니다: SETTINGS | WINDOW_UPDATE | 우선순위 | 유사헤더순서
	wp, gp := strings.Split(want.Akamai, "|"), strings.Split(got.Akamai, "|")
	labels := []string{"SETTINGS", "WINDOW_UPDATE", "우선순위", "유사헤더 순서"}
	for i, label := range labels {
		if i >= len(wp) || i >= len(gp) {
			continue
		}
		mark := "✅"
		if wp[i] != gp[i] {
			mark = "❌"
		}
		t.Logf("%s %-16s 골든 %-34s 실측 %s", mark, label, wp[i], gp[i])
	}

	t.Log(strings.Repeat("─", 78))
	t.Logf("골든 헤더 순서: %s", strings.Join(want.HeaderOrder, ", "))
	t.Logf("실측 헤더 순서: %s", strings.Join(got.HeaderOrder, ", "))
	if eqStrings(want.HeaderOrder, got.HeaderOrder) {
		t.Log("★ 헤더 순서 일치")
	} else {
		onlyWant, onlyGot := diffStrings(want.HeaderOrder, got.HeaderOrder)
		if len(onlyWant) > 0 {
			t.Logf("  골든에만: %s", strings.Join(onlyWant, ", "))
		}
		if len(onlyGot) > 0 {
			t.Logf("  실측에만: %s", strings.Join(onlyGot, ", "))
		}
		if len(onlyWant) == 0 && len(onlyGot) == 0 {
			t.Log("  구성은 같고 순서만 다릅니다")
		}
	}
}

func eqStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func diffStrings(want, got []string) (onlyWant, onlyGot []string) {
	wm, gm := map[string]bool{}, map[string]bool{}
	for _, x := range want {
		wm[x] = true
	}
	for _, x := range got {
		gm[x] = true
	}
	for _, x := range want {
		if !gm[x] {
			onlyWant = append(onlyWant, x)
		}
	}
	for _, x := range got {
		if !wm[x] {
			onlyGot = append(onlyGot, x)
		}
	}
	return
}
