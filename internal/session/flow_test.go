package session

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func newFlowServer(t *testing.T) (*Flow, string) {
	t.Helper()
	f := NewFlow(nil)
	srv := httptest.NewServer(f.Handler(func(*http.Request) int { return 1 }))
	t.Cleanup(srv.Close)
	return f, srv.URL
}

func get(t *testing.T, c *http.Client, url string, hdr map[string]string) *http.Response {
	t.Helper()
	req, err := http.NewRequest("GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("GET %s: %v", url, err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	return resp
}

// TestFlowPagesLinkTogether는 흐름이 실제로 이어지는지 봅니다.
// 끊어져 있으면 사람이 클릭해도 끝까지 못 갑니다.
func TestFlowPagesLinkTogether(t *testing.T) {
	_, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	steps := []struct{ path, mustContain string }{
		{"/", `href="/item"`},
		{"/item", `href="/form"`},
		{"/form", `action="/submit"`},
		{"/done", `id="done"`},
	}
	for _, s := range steps {
		req, _ := http.NewRequest("GET", url+s.path, nil)
		resp, err := c.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", s.path, err)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode != 200 {
			t.Errorf("%s 상태 %d", s.path, resp.StatusCode)
		}
		if !strings.Contains(string(body), s.mustContain) {
			t.Errorf("%s에 %q가 없음 — 흐름이 끊김", s.path, s.mustContain)
		}
	}
}

// TestFlowSubmitRedirectsToDone은 제출이 완료로 이어지는지 봅니다.
func TestFlowSubmitRedirectsToDone(t *testing.T) {
	_, url := newFlowServer(t)
	c := &http.Client{
		Timeout:       5 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	resp, err := c.Post(url+"/submit", "application/x-www-form-urlencoded",
		strings.NewReader("name=홍길동"))
	if err != nil {
		t.Fatalf("POST: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusSeeOther {
		t.Errorf("상태 = %d, want 303", resp.StatusCode)
	}
	if loc := resp.Header.Get("Location"); loc != "/done" {
		t.Errorf("Location = %q, want /done", loc)
	}
}

// TestFlowUnknownPathIs404는 오타를 조용히 200으로 답하지 않는지 봅니다.
// ServeMux의 "/"는 아무 경로나 받으므로 명시적으로 막아야 합니다.
func TestFlowUnknownPathIs404(t *testing.T) {
	_, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}
	if resp := get(t, c, url+"/없는경로", nil); resp.StatusCode != 404 {
		t.Errorf("상태 = %d, want 404", resp.StatusCode)
	}
}

// TestFlowAssetsRevalidate는 조건부 요청이 304를 받는지 봅니다.
// ETag가 없으면 캐시 행동이라는 관측점 자체가 사라집니다.
func TestFlowAssetsRevalidate(t *testing.T) {
	_, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	first := get(t, c, url+"/s/app.css", nil)
	etag := first.Header.Get("ETag")
	if etag == "" {
		t.Fatal("ETag가 없음 — 재검증을 관측할 수 없습니다")
	}
	if first.StatusCode != 200 {
		t.Errorf("첫 요청 상태 = %d", first.StatusCode)
	}

	second := get(t, c, url+"/s/app.css", map[string]string{"If-None-Match": etag})
	if second.StatusCode != http.StatusNotModified {
		t.Errorf("조건부 요청 상태 = %d, want 304", second.StatusCode)
	}
}

// TestFlowAssetsHaveDistinctETags는 자산마다 ETag가 다른지 봅니다.
// 같으면 엉뚱한 자산이 304로 돌아가 계측이 틀어집니다.
func TestFlowAssetsHaveDistinctETags(t *testing.T) {
	_, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	seen := map[string]string{}
	for _, p := range []string{"/s/app.css", "/s/app.js", "/s/pic.png"} {
		e := get(t, c, url+p, nil).Header.Get("ETag")
		if prev, dup := seen[e]; dup {
			t.Errorf("%s와 %s의 ETag가 같음: %s", prev, p, e)
		}
		seen[e] = p
	}
}

// TestFlowPixelIsRealPNG는 이미지가 진짜 PNG인지 봅니다.
// 깨진 바이트면 브라우저가 image 요청 자체를 안 낼 수 있습니다.
func TestFlowPixelIsRealPNG(t *testing.T) {
	if string(pixelPNG[1:4]) != "PNG" {
		t.Error("PNG 서명이 아님")
	}
	if string(pixelPNG[len(pixelPNG)-8:len(pixelPNG)-4]) != "IEND" {
		t.Error("IEND 청크가 없음")
	}
}

// TestFlowWaitReturnsWhenDone은 /done에 닿으면 대기가 풀리는지 봅니다.
func TestFlowWaitReturnsWhenDone(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	go func() {
		time.Sleep(50 * time.Millisecond)
		get(t, c, url+"/done", nil)
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if err := f.Wait(ctx, 0); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

// TestFlowWaitDistinguishesCauses는 오류가 원인을 구분하는지 봅니다.
// "아무도 안 옴"과 "오다 말았음"은 고칠 곳이 다릅니다.
func TestFlowWaitDistinguishesCauses(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	ctx, cancel := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel()
	err := f.Wait(ctx, 0)
	if err == nil || !strings.Contains(err.Error(), "접속이 없었습니다") {
		t.Errorf("접속 없음 오류 = %v", err)
	}

	get(t, c, url+"/", nil)
	ctx2, cancel2 := context.WithTimeout(context.Background(), 80*time.Millisecond)
	defer cancel2()
	err = f.Wait(ctx2, 0)
	if err == nil || !strings.Contains(err.Error(), "멈췄습니다") {
		t.Errorf("중단 오류 = %v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "/") {
		t.Errorf("마지막 경로가 안 실림: %v", err)
	}
}

// TestFlowWaitIsIdempotent는 /done을 두 번 밟아도 안 터지는지 봅니다.
// 채널을 두 번 닫으면 패닉입니다.
func TestFlowWaitIsIdempotent(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	get(t, c, url+"/done", nil)
	get(t, c, url+"/done", nil)

	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := f.Wait(ctx, 0); err != nil {
		t.Fatalf("Wait: %v", err)
	}
}

// TestFlowRecordsThroughRecorder는 흐름이 기록기를 실제로 거치는지 봅니다.
func TestFlowRecordsThroughRecorder(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	get(t, c, url+"/", nil)
	get(t, c, url+"/s/app.css", map[string]string{"Sec-Fetch-Dest": "style"})

	hits := f.Recorder().Hits()
	if len(hits) != 2 {
		t.Fatalf("기록 %d건, want 2", len(hits))
	}
	m := Analyze(hits)
	if m.Kinds["style"] != 1 {
		t.Errorf("style이 안 세어짐: %v", m.Kinds)
	}
}

// TestWaitQuietFollowsTrailingRequests는 꼬리처럼 이어지는 요청을 끝까지
// 따라가는지 봅니다.
//
// 고정 시간만큼 자면 그 창 밖으로 나간 하위 리소스가 빠집니다. 같은
// 흐름인데 셈이 달라지면 비교가 성립하지 않습니다. 실제로 요청 수가
// 16이 아니라 15로 잡히는 일이 있었습니다.
//
// 정적 대기가 보장하는 것은 "간격이 settle보다 짧게 이어지는 동안은
// 계속 기다린다"입니다. settle보다 긴 침묵 뒤에 오는 것은 원리상 못
// 기다립니다 — 끝난 것과 구분할 방법이 없습니다.
func TestWaitQuietFollowsTrailingRequests(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	get(t, c, url+"/done", nil)

	// 120ms 간격으로 셋이 더 옵니다. 마지막은 360ms 뒤라서 고정
	// 200ms였다면 놓쳤을 것들입니다.
	const settle = 200 * time.Millisecond
	go func() {
		for range 3 {
			time.Sleep(120 * time.Millisecond)
			get(t, c, url+"/s/app.css", map[string]string{"Sec-Fetch-Dest": "style"})
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	start := time.Now()
	if err := f.Wait(ctx, settle); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	took := time.Since(start)

	if n := len(f.Recorder().Hits()); n != 4 {
		t.Errorf("요청 %d건, want 4 — 꼬리를 놓쳤습니다", n)
	}
	// 고정 대기였다면 settle에서 끊겼을 것입니다.
	if took < settle {
		t.Errorf("%v 만에 끝남 — 기다리지 않았습니다", took)
	}
	t.Logf("꼬리를 따라가느라 %v 기다림 (고정이었다면 %v)", took, settle)
}

// TestWaitQuietStopsOnEndlessTraffic은 끝없이 오는 페이지에 매달리지
// 않는지 봅니다. 광고나 폴링이 계속 요청을 내면 영원히 못 끝냅니다.
func TestWaitQuietStopsOnEndlessTraffic(t *testing.T) {
	f, url := newFlowServer(t)
	c := &http.Client{Timeout: 5 * time.Second}

	get(t, c, url+"/done", nil)

	stop := make(chan struct{})
	defer close(stop)
	go func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(20 * time.Millisecond):
				req, _ := http.NewRequest("GET", url+"/s/app.js", nil)
				if resp, err := c.Do(req); err == nil {
					resp.Body.Close()
				}
			}
		}
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	const settle = 100 * time.Millisecond
	start := time.Now()
	if err := f.Wait(ctx, settle); err != nil {
		t.Fatalf("Wait: %v", err)
	}
	took := time.Since(start)

	// 상한(settle의 8배)을 크게 넘기지 않아야 합니다.
	if took > settle*maxSettleFactor*2 {
		t.Errorf("끝없는 트래픽에 %v 매달림 (상한 %v)", took, settle*maxSettleFactor)
	}
	t.Logf("끊는 데 %v (상한 %v)", took, settle*maxSettleFactor)
}
