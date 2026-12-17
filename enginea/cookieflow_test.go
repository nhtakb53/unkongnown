package enginea

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/probe"
)

// TestCookieFlowMatchesEngineB는 쿠키와 리퍼러가 붙은 요청에서도
// 진짜 Chrome과 헤더 순서·값이 같은지 봅니다.
//
// 수동 골든은 첫 내비게이션만 담고 있어 쿠키도 리퍼러도 없습니다. 그
// 경우의 순서는 골든으로 확인할 수 없습니다. 다만 Engine B는 진짜
// Chrome을 몰고 골든과 일치하는 것이 이미 검증돼 있으므로, 골든이
// 덮지 못하는 경우의 자 노릇을 할 수 있습니다.
func TestCookieFlowMatchesEngineB(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome이 없어 건너뜁니다: %v", err)
	}

	record := func(t *testing.T, drive func(url string)) map[string]capturedReq {
		t.Helper()

		var mu sync.Mutex
		got := map[string]capturedReq{}

		h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			c, err := probe.NewCapture(r, "")
			if err != nil {
				http.Error(w, err.Error(), 500)
				return
			}
			var order []string
			if c.HTTP2 != nil {
				order = c.HTTP2.HeaderOrder
			}
			mu.Lock()
			got[r.URL.Path] = capturedReq{
				order:      order,
				secFetch:   r.Header.Get("Sec-Fetch-Site"),
				cookie:     r.Header.Get("Cookie"),
				referer:    r.Header.Get("Referer"),
				headerSeen: len(order),
			}
			mu.Unlock()

			switch r.URL.Path {
			case "/":
				http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/"})
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(`<!doctype html><html><body>
<h1 id="one">첫 페이지</h1><a id="go" href="/second">다음</a></body></html>`))
			case "/second":
				w.Header().Set("Content-Type", "text/html; charset=utf-8")
				_, _ = w.Write([]byte(`<!doctype html><html><body><h1 id="two">둘째</h1></body></html>`))
			default:
				http.NotFound(w, r)
			}
		})

		_, url := newProbeServer(t, h)
		drive(url)

		mu.Lock()
		defer mu.Unlock()
		out := map[string]capturedReq{}
		for k, v := range got {
			out[k] = v
		}
		return out
	}

	// 진짜 Chrome: 첫 페이지를 열고 링크를 클릭합니다.
	chrome := record(t, func(url string) {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()

		s, err := engine.Open(ctx, engine.Options{Headless: true, IgnoreCertErrors: true})
		if err != nil {
			t.Fatalf("브라우저: %v", err)
		}
		defer s.Close()

		if err := s.Navigate(ctx, url); err != nil {
			t.Fatalf("이동: %v", err)
		}
		if err := s.Click(ctx, "#go"); err != nil {
			t.Fatalf("클릭: %v", err)
		}
		if err := s.WaitFor(ctx, "#two"); err != nil {
			t.Fatalf("둘째 페이지: %v", err)
		}
	})

	// Engine A: 같은 두 요청을 보냅니다.
	//
	// 연결을 돌려쓴 채로 잽니다. 브라우저가 실제로 하는 방식이고,
	// 계측도 그 상태에서 두 번째 요청을 짚을 수 있어야 합니다.
	ours := record(t, func(url string) {
		c := New(Options{InsecureSkipVerify: true, Timeout: 30 * time.Second})
		defer c.Close()

		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()

		for _, p := range []string{"", "second"} {
			resp, err := c.Get(ctx, url+p)
			if err != nil {
				t.Fatalf("GET %s: %v", p, err)
			}
			_, _ = io.Copy(io.Discard, resp.Body)
			resp.Body.Close()
		}
	})

	for _, path := range []string{"/", "/second"} {
		cr, ok := chrome[path]
		if !ok {
			t.Errorf("Chrome이 %s를 안 받음", path)
			continue
		}
		or := ours[path]

		t.Logf("── %s ──", path)
		t.Logf("  Chrome   sec-fetch-site=%-12q cookie=%-12q referer=%v",
			cr.secFetch, cr.cookie, cr.referer != "")
		t.Logf("  EngineA  sec-fetch-site=%-12q cookie=%-12q referer=%v",
			or.secFetch, or.cookie, or.referer != "")
		t.Logf("  Chrome  순서: %s", strings.Join(cr.order, ", "))
		t.Logf("  EngineA 순서: %s", strings.Join(or.order, ", "))
		if !eqStrings(cr.order, or.order) {
			t.Errorf("%s 헤더 순서 불일치\n  Chrome : %v\n  EngineA: %v",
				path, cr.order, or.order)
		}
		if cr.secFetch != or.secFetch {
			t.Errorf("%s sec-fetch-site: Chrome %q, EngineA %q",
				path, cr.secFetch, or.secFetch)
		}
		if cr.cookie != or.cookie {
			t.Errorf("%s cookie: Chrome %q, EngineA %q", path, cr.cookie, or.cookie)
		}
		if (cr.referer != "") != (or.referer != "") {
			t.Errorf("%s referer 유무가 다름: Chrome %v, EngineA %v",
				path, cr.referer != "", or.referer != "")
		}
	}
}

type capturedReq struct {
	order      []string
	secFetch   string
	cookie     string
	referer    string
	headerSeen int
}
