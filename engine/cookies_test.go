package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func cookieFixture(t *testing.T) string {
	t.Helper()
	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		// "/"는 안 잡힌 모든 경로를 받습니다. 파비콘도 여기로 옵니다.
		//
		// 그대로 두면 이 핸들러가 파비콘 요청에도 쿠키를 다시 심습니다.
		// ClearCookies가 지운 뒤에 그 요청이 도착하면 쿠키가 되살아나고,
		// 지워지기를 기다리는 루프는 영영 0을 못 봅니다. 실측에서
		// 리눅스 러너의 TestClearCookies가 20초를 꽉 채우고 죽었습니다.
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}

		// HttpOnly 세션 쿠키 — document.cookie로는 안 보입니다.
		//
		// 값은 ASCII여야 합니다. net/http는 쿠키 값의 유효하지 않은
		// 바이트를 조용히 버려서, 한글을 넣으면 빈 값이 나갑니다.
		http.SetCookie(w, &http.Cookie{
			Name: "sid", Value: "secret-123", Path: "/", HttpOnly: true,
		})
		http.SetCookie(w, &http.Cookie{
			Name: "theme", Value: "dark", Path: "/",
		})
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">쿠키</h1>`)
	})
	mux.HandleFunc("/echo", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<h1 id="t">%s</h1>`, r.Header.Get("Cookie"))
	})
	return newHTTPFixture(t, mux)
}

// TestCookiesSeesHttpOnly는 HttpOnly 쿠키를 읽는지 봅니다.
//
// document.cookie로는 안 보입니다. 그런데 세션 쿠키는 거의 항상
// HttpOnly라 정작 필요한 것을 못 봅니다.
func TestCookiesSeesHttpOnly(t *testing.T) {
	s, ctx := newSession(t)
	url := cookieFixture(t)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	got, err := s.Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies: %v", err)
	}
	byName := map[string]Cookie{}
	for _, c := range got {
		byName[c.Name] = c
	}

	sid, ok := byName["sid"]
	if !ok {
		t.Fatalf("HttpOnly 쿠키를 못 봄: %+v", got)
	}
	if sid.Value != "secret-123" {
		t.Errorf("sid = %q", sid.Value)
	}
	if !sid.HTTPOnly {
		t.Error("HttpOnly 표시가 안 옴")
	}
	// 대조: JS로는 안 보여야 합니다.
	var js string
	_ = s.Eval(ctx, "document.cookie", &js)
	if len(js) > 0 && contains(js, "sid=") {
		t.Errorf("HttpOnly인데 document.cookie에 보임: %q", js)
	}
	if !contains(js, "theme=") {
		t.Errorf("보통 쿠키는 JS에도 보여야 함: %q", js)
	}
}

// TestSetCookiesRestoresSession은 저장한 쿠키를 다시 심어 세션을
// 되살릴 수 있는지 봅니다. 스위트에서 제일 흔한 절약입니다.
func TestSetCookiesRestoresSession(t *testing.T) {
	url := cookieFixture(t)

	// 첫 세션: 쿠키를 받아 저장합니다.
	var saved []Cookie
	func() {
		s, ctx := newSessionNoCleanup(t)
		defer s.Close()
		if err := s.Navigate(ctx, url); err != nil {
			t.Fatalf("이동: %v", err)
		}
		var err error
		saved, err = s.Cookies(ctx)
		if err != nil {
			t.Fatalf("Cookies: %v", err)
		}
	}()
	if len(saved) == 0 {
		t.Fatal("저장한 쿠키가 없음")
	}

	// 새 세션: 로그인 없이 쿠키만 심습니다.
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, url+"/echo"); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.SetCookies(ctx, saved...); err != nil {
		t.Fatalf("SetCookies: %v", err)
	}
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}

	sent := mustText(t, s, ctx, "#t")
	if !contains(sent, "sid=secret-123") {
		t.Errorf("심은 쿠키가 안 실림: %q", sent)
	}
}

// TestSetCookiesWithoutDomain은 도메인을 안 줘도 현재 주소로 심는지
// 봅니다. 일일이 적게 하면 쓰기 번거롭습니다.
func TestSetCookiesWithoutDomain(t *testing.T) {
	s, ctx := newSession(t)
	url := cookieFixture(t)

	if err := s.Navigate(ctx, url+"/echo"); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if err := s.SetCookies(ctx, Cookie{Name: "planted", Value: "yes"}); err != nil {
		t.Fatalf("SetCookies: %v", err)
	}
	if err := s.Reload(ctx); err != nil {
		t.Fatalf("Reload: %v", err)
	}
	if got := mustText(t, s, ctx, "#t"); !contains(got, "planted=yes") {
		t.Errorf("쿠키가 안 실림: %q", got)
	}
}

// TestCookieFixturePlantsOnlyAtRoot는 픽스처가 다른 경로에는 쿠키를
// 심지 않는지 봅니다.
//
// 심으면 파비콘 한 번에 ClearCookies가 무한정 기다리게 됩니다. 제품이
// 아니라 픽스처가 원인인데, 증상은 제품 버그처럼 보입니다.
func TestCookieFixturePlantsOnlyAtRoot(t *testing.T) {
	url := cookieFixture(t)

	res, err := http.Get(url + "/favicon.ico")
	if err != nil {
		t.Fatalf("요청: %v", err)
	}
	defer res.Body.Close()

	if got := res.Header.Values("Set-Cookie"); len(got) != 0 {
		t.Errorf("루트가 아닌 경로에 쿠키를 심습니다: %v", got)
	}
}

func TestClearCookies(t *testing.T) {
	s, ctx := newSession(t)
	url := cookieFixture(t)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	if got, _ := s.Cookies(ctx); len(got) == 0 {
		t.Fatal("쿠키가 안 생김")
	}
	if err := s.ClearCookies(ctx); err != nil {
		t.Fatalf("ClearCookies: %v", err)
	}
	got, err := s.Cookies(ctx)
	if err != nil {
		t.Fatalf("Cookies: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("지운 뒤에도 %d개 남음: %+v", len(got), got)
	}
}

func TestCookieByName(t *testing.T) {
	s, ctx := newSession(t)
	url := cookieFixture(t)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}
	c, ok, err := s.Cookie(ctx, "theme")
	if err != nil {
		t.Fatalf("Cookie: %v", err)
	}
	if !ok || c.Value != "dark" {
		t.Errorf("theme = %+v (ok=%v)", c, ok)
	}
	if _, ok, _ := s.Cookie(ctx, "없는것"); ok {
		t.Error("없는 쿠키를 있다고 함")
	}
}

// TestSessionCookieHasNoExpiry는 세션 쿠키를 만료된 것으로 만들지
// 않는지 봅니다. CDP는 -1로 주는데 그것을 그대로 시각으로 바꾸면
// 1969년이 됩니다.
func TestSessionCookieHasNoExpiry(t *testing.T) {
	got := cdpCookie{Name: "s", Expires: -1}.toCookie()
	if !got.Expires.IsZero() {
		t.Errorf("세션 쿠키 만료 = %v, want 제로값", got.Expires)
	}
	withExp := cdpCookie{Name: "s", Expires: 1e9}.toCookie()
	if withExp.Expires.IsZero() {
		t.Error("만료가 있는 쿠키인데 제로값")
	}
}

func TestHTTPCookiesConversion(t *testing.T) {
	in := []Cookie{{
		Name: "sid", Value: "v", Domain: "example.com", Path: "/",
		HTTPOnly: true, Secure: true, SameSite: "Lax",
		Expires: time.Unix(1e9, 0),
	}}
	out := HTTPCookies(in)
	if len(out) != 1 {
		t.Fatalf("%d개", len(out))
	}
	c := out[0]
	if c.Name != "sid" || c.Value != "v" || !c.HttpOnly || !c.Secure {
		t.Errorf("변환 = %+v", c)
	}
	if c.SameSite != http.SameSiteLaxMode {
		t.Errorf("SameSite = %v", c.SameSite)
	}
	if c.Expires.IsZero() {
		t.Error("만료가 안 넘어감")
	}
}

func contains(s, sub string) bool {
	return len(sub) == 0 || (len(s) >= len(sub) && indexOf(s, sub) >= 0)
}

func indexOf(s, sub string) int {
	for i := 0; i+len(sub) <= len(s); i++ {
		if s[i:i+len(sub)] == sub {
			return i
		}
	}
	return -1
}

// 쿠키를 못 지웠을 때 이유를 말하는가.
//
// 리눅스 러너에서 이 경로로 20초를 태우고 "2개 남음"만 남겼습니다. 그
// 말로는 무엇이 남았는지도, 왜인지도 알 수 없습니다. 실제 원인은 픽스처가
// 파비콘 요청에도 쿠키를 다시 심는 것이었는데, 이름만 나왔어도 바로
// 보였을 것입니다.

// clearFailure의 두 갈래를 봅니다.
//
// 브라우저로 이 갈래를 재려다 실패했습니다. 페이지가 쿠키를 되심게
// 만들어도 되심기 사이에는 빈 순간이 있고, 확인 루프는 0을 보는 즉시
// 성공으로 끝냅니다. 오래 폴링할수록 그 틈에 걸릴 확률이 커져서, 시험이
// 기계 속도에 따라 갈렸습니다. 메시지를 만드는 부분만 떼어 재면 그
// 변수가 사라집니다.

func TestClearFailureNamesWhatSurvived(t *testing.T) {
	err := clearFailure(true,
		[]cdpCookie{{Name: "sid", Value: "secret-123"}, {Name: "theme", Value: "dark"}},
		nil, context.DeadlineExceeded)

	if !strings.Contains(err.Error(), "sid") || !strings.Contains(err.Error(), "theme") {
		t.Errorf("무엇이 남았는지 안 밝힙니다: %v", err)
	}
	if strings.Contains(err.Error(), "secret-123") {
		t.Errorf("쿠키 값이 오류 메시지에 샜습니다: %v", err)
	}
	if strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("읽는 데 성공했는데 확인 실패라고 합니다: %v", err)
	}
}

func TestClearFailureSaysWhenItNeverRead(t *testing.T) {
	// 한 번도 못 읽었으면 남은 개수를 말할 자격이 없습니다.
	err := clearFailure(false, nil, errors.New("cdp: 막힘"), context.DeadlineExceeded)

	if !strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("확인 실패를 안 지워짐으로 말합니다: %v", err)
	}
	if !strings.Contains(err.Error(), "cdp: 막힘") {
		t.Errorf("왜 못 읽었는지가 없습니다: %v", err)
	}
}

func TestClearFailureTrustsTheLastGoodRead(t *testing.T) {
	// 마지막 호출이 마감에 잘려도, 그 전에 읽은 것이 있으면 그것을
	// 믿습니다. 이 구분이 없으면 느린 기계에서 판정이 뒤집힙니다.
	err := clearFailure(true,
		[]cdpCookie{{Name: "sid"}},
		context.DeadlineExceeded, // 마지막 호출은 잘렸습니다
		context.DeadlineExceeded)

	if strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("읽은 적이 있는데 확인 실패로 뒤집혔습니다: %v", err)
	}
	if !strings.Contains(err.Error(), "sid") {
		t.Errorf("마지막으로 읽은 것을 안 씁니다: %v", err)
	}
}

func TestCookieNamesOmitsValues(t *testing.T) {
	got := cookieNames([]cdpCookie{
		{Name: "theme", Value: "dark"},
		{Name: "sid", Value: "secret-123"},
	})
	if got != "sid, theme" {
		t.Errorf("cookieNames = %q, want %q", got, "sid, theme")
	}
}

func TestClearCookiesSaysWhenItCouldNotCheck(t *testing.T) {
	// "안 지워졌다"와 "지워졌는지 확인을 못 했다"는 고칠 곳이 다릅니다.
	// 확인 호출이 실패하는 동안 앞의 문장을 내보내면, 있지도 않은 쿠키를
	// 쫓게 됩니다.
	s, _ := newSession(t)

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	t.Cleanup(cancel)

	url := cookieFixture(t)
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	// 확인 호출만 막습니다. 지우기는 그대로 됩니다.
	s.Conn().Forbid("시험: 확인 실패를 만듭니다", "Network.getCookies")

	short, cancelShort := context.WithTimeout(ctx, 2*time.Second)
	defer cancelShort()

	err := s.ClearCookies(short)
	if err == nil {
		t.Fatal("확인을 못 하는데 지워졌다고 합니다")
	}
	if !strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("확인 실패를 안 지워짐으로 말합니다: %v", err)
	}
}

// 확인 루프. 브라우저 없이 돕니다.
//
// 루프를 함수로 뗀 이유가 여기 있습니다. 브라우저로는 "읽기는 되는데
// 쿠키가 계속 남아 있는" 상황을 안정적으로 못 만듭니다.

func TestVerifyClearedReturnsWhenCookiesGo(t *testing.T) {
	n := 0
	err := verifyCleared(context.Background(), time.Millisecond, nil,
		func() ([]cdpCookie, error) {
			n++
			if n < 3 {
				return []cdpCookie{{Name: "sid"}}, nil
			}
			return nil, nil
		})
	if err != nil {
		t.Errorf("사라졌는데 오류: %v", err)
	}
	if n != 3 {
		t.Errorf("%d번 물어봤습니다 — 사라지자마자 끝나야 합니다", n)
	}
}

func TestVerifyClearedNamesSurvivorsAfterGoodReads(t *testing.T) {
	// 읽기는 내내 성공했고 쿠키가 남아 있는 경우입니다. 여기서
	// "확인하지 못함"이 나오면 엉뚱한 곳을 뒤지게 됩니다.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := verifyCleared(ctx, time.Millisecond, nil, func() ([]cdpCookie, error) {
		return []cdpCookie{{Name: "sid", Value: "secret-123"}}, nil
	})
	if err == nil {
		t.Fatal("계속 남아 있는데 지워졌다고 합니다")
	}
	if strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("읽기는 다 됐는데 확인 실패라고 합니다: %v", err)
	}
	if !strings.Contains(err.Error(), "sid") {
		t.Errorf("무엇이 남았는지 안 밝힙니다: %v", err)
	}
}

func TestVerifyClearedTrustsEarlierReadWhenTheLastOneIsCutOff(t *testing.T) {
	// 마감이 다가오면 마지막 호출은 거의 늘 잘립니다. 그것만 보고
	// 판정을 뒤집으면 안 됩니다.
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	n := 0
	err := verifyCleared(ctx, time.Millisecond, nil, func() ([]cdpCookie, error) {
		n++
		if n == 1 {
			return []cdpCookie{{Name: "sid"}}, nil
		}
		return nil, context.DeadlineExceeded
	})
	if err == nil {
		t.Fatal("남아 있는데 지워졌다고 합니다")
	}
	if strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("첫 읽기가 성공했는데 확인 실패로 뒤집혔습니다: %v", err)
	}
	if !strings.Contains(err.Error(), "sid") {
		t.Errorf("마지막으로 읽은 것을 안 씁니다: %v", err)
	}
}

func TestVerifyClearedSaysWhenItNeverRead(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Millisecond)
	defer cancel()

	err := verifyCleared(ctx, time.Millisecond, nil, func() ([]cdpCookie, error) {
		return nil, errors.New("cdp: 막힘")
	})
	if err == nil || !strings.Contains(err.Error(), "확인하지 못함") {
		t.Errorf("한 번도 못 읽었는데 그렇게 말하지 않습니다: %v", err)
	}
}

func TestVerifyClearedStopsWhenConnectionDies(t *testing.T) {
	closed := make(chan struct{})
	close(closed)

	err := verifyCleared(context.Background(), time.Millisecond, closed,
		func() ([]cdpCookie, error) { return []cdpCookie{{Name: "sid"}}, nil })
	if err == nil || !strings.Contains(err.Error(), "연결이 끊김") {
		t.Errorf("연결이 죽었는데 안 알립니다: %v", err)
	}
}
