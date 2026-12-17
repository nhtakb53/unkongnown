package enginea

import (
	"net/http"
	"net/url"
	"strings"
	"sync"
	"testing"
	"time"
)

func mustURL(t *testing.T, s string) *url.URL {
	t.Helper()
	u, err := url.Parse(s)
	if err != nil {
		t.Fatalf("URL %q: %v", s, err)
	}
	return u
}

// TestSecFetchSiteClassifies는 리퍼러와 목적지의 관계를 제대로
// 분류하는지 봅니다. 이 값은 추측이 아니라 유도되는 값이라 정답이 있습니다.
func TestSecFetchSiteClassifies(t *testing.T) {
	tests := []struct {
		referer, to, want string
	}{
		{"", "https://example.com/", "none"},
		{"https://example.com/a", "https://example.com/b", "same-origin"},
		// 기본 포트는 생략해도 같은 출처입니다.
		{"https://example.com:443/a", "https://example.com/b", "same-origin"},
		// 포트가 다르면 출처는 다르지만 사이트는 같습니다.
		// 사이트는 (스킴, 등록 가능 도메인)이라 포트가 들어가지 않습니다.
		{"https://example.com/a", "https://example.com:8443/b", "same-site"},
		// 등록 가능 도메인이 같으면 same-site입니다.
		{"https://a.example.com/", "https://b.example.com/", "same-site"},
		{"https://a.example.co.kr/", "https://b.example.co.kr/", "same-site"},
		// 공개 접미사가 다르면 남입니다. co.kr 전체가 한 사이트가 되면 안 됩니다.
		{"https://example.co.kr/", "https://other.co.kr/", "cross-site"},
		{"https://example.com/", "https://other.com/", "cross-site"},
		// 스킴이 다르면 same-site가 아닙니다 (schemeful same-site).
		{"http://a.example.com/", "https://b.example.com/", "cross-site"},
		// 깨진 리퍼러는 none으로 떨어져야지 터지면 안 됩니다.
		{"::엉망::", "https://example.com/", "none"},
	}
	for _, tt := range tests {
		got := secFetchSite(tt.referer, mustURL(t, tt.to))
		if got != tt.want {
			t.Errorf("secFetchSite(%q → %q) = %q, want %q",
				tt.referer, tt.to, got, tt.want)
		}
	}
}

// TestSecFetchSiteHandlesHostsOutsideThePSL은 공개 접미사 목록에 없는
// 이름을 다루는지 봅니다. localhost와 IP가 여기 해당합니다.
func TestSecFetchSiteHandlesHostsOutsideThePSL(t *testing.T) {
	tests := []struct {
		referer, to, want string
	}{
		{"https://localhost/a", "https://localhost/b", "same-origin"},
		{"https://127.0.0.1/a", "https://127.0.0.1/b", "same-origin"},
		// 호스트가 다르면 남입니다. 둘 다 PSL에 없다고 같은 사이트로
		// 묶으면 엉뚱한 곳에 same-site를 말하게 됩니다.
		{"https://localhost/", "https://127.0.0.1/", "cross-site"},
		{"https://wk-probe.localhost/", "https://other.localhost/", "cross-site"},
	}
	for _, tt := range tests {
		got := secFetchSite(tt.referer, mustURL(t, tt.to))
		if got != tt.want {
			t.Errorf("secFetchSite(%q → %q) = %q, want %q",
				tt.referer, tt.to, got, tt.want)
		}
	}
}

// TestRefererFollowsChromePolicy는 Chrome의 기본 정책
// (strict-origin-when-cross-origin)을 따르는지 봅니다.
func TestRefererFollowsChromePolicy(t *testing.T) {
	tests := []struct {
		from, to, want string
	}{
		// 같은 출처면 경로까지 전부 보냅니다.
		{"https://example.com/a/b?q=1", "https://example.com/c", "https://example.com/a/b?q=1"},
		// 교차 출처면 출처만 보냅니다. 경로가 새면 안 됩니다.
		{"https://example.com/비밀/경로", "https://other.com/", "https://example.com/"},
		{"https://a.example.com/x", "https://b.example.com/", "https://a.example.com/"},
		// https에서 http로 내려가면 아예 안 보냅니다.
		{"https://example.com/a", "http://example.com/b", ""},
		// http에서 https로 올라가는 것은 강등이 아닙니다.
		{"http://example.com/a", "http://example.com/b", "http://example.com/a"},
	}
	for _, tt := range tests {
		got := refererFor(mustURL(t, tt.from), mustURL(t, tt.to))
		if got != tt.want {
			t.Errorf("refererFor(%s → %s) = %q, want %q", tt.from, tt.to, got, tt.want)
		}
	}

	if got := refererFor(nil, mustURL(t, "https://example.com/")); got != "" {
		t.Errorf("출발지가 없으면 빈 문자열이어야 함: %q", got)
	}
}

// TestRefererStripsFragmentAndCredentials는 리퍼러에 실리면 안 되는 것을
// 지우는지 봅니다. 프래그먼트와 인증 정보는 새면 곤란합니다.
func TestRefererStripsFragmentAndCredentials(t *testing.T) {
	from := mustURL(t, "https://user:pw@example.com/a#조각")
	to := mustURL(t, "https://example.com/b")

	got := refererFor(from, to)
	if strings.Contains(got, "조각") || strings.Contains(got, "#") {
		t.Errorf("프래그먼트가 남음: %q", got)
	}
	if strings.Contains(got, "user") || strings.Contains(got, "pw") {
		t.Errorf("인증 정보가 남음: %q", got)
	}
}

// --- 실제 요청 ---

// TestCookiesPersistAcrossRequests는 쿠키가 다음 요청에 실리는지 봅니다.
// 로그인이 필요한 흐름은 이것 없이는 진행되지 않습니다.
func TestCookiesPersistAcrossRequests(t *testing.T) {
	var mu sync.Mutex
	var seen []string

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Cookie"))
		mu.Unlock()

		if r.URL.Path == "/" {
			http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/"})
		}
		_, _ = w.Write([]byte("ok"))
	}))

	for _, p := range []string{"", "second", "third"} {
		resp, _ := doGet(t, c, url+p)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 3 {
		t.Fatalf("요청 %d건", len(seen))
	}
	if seen[0] != "" {
		t.Errorf("첫 요청에 쿠키가 있음: %q", seen[0])
	}
	for i, want := range []string{"sid=abc123", "sid=abc123"} {
		if seen[i+1] != want {
			t.Errorf("%d번째 요청 쿠키 = %q, want %q", i+2, seen[i+1], want)
		}
	}
}

// TestNoCookiesOptionDisablesJar는 옵션이 실제로 끄는지 봅니다.
func TestNoCookiesOptionDisablesJar(t *testing.T) {
	var mu sync.Mutex
	var seen []string

	_, url := newProbeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Cookie"))
		mu.Unlock()
		http.SetCookie(w, &http.Cookie{Name: "sid", Value: "abc123", Path: "/"})
		_, _ = w.Write([]byte("ok"))
	}))

	c := New(Options{InsecureSkipVerify: true, NoCookies: true, Timeout: 30 * time.Second})
	defer c.Close()

	if c.Jar() != nil {
		t.Error("NoCookies인데 저장소가 있음")
	}
	for range 2 {
		resp, _ := doGet(t, c, url)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	for i, got := range seen {
		if got != "" {
			t.Errorf("%d번째 요청에 쿠키가 실림: %q", i+1, got)
		}
	}
}

// TestRefererAndSecFetchSiteAdvanceTogether는 두 번째 요청부터
// 브라우저처럼 보이는지 봅니다.
//
// 매 요청이 sec-fetch-site: none인 브라우저는 없습니다.
func TestRefererAndSecFetchSiteAdvanceTogether(t *testing.T) {
	type req struct{ referer, site string }
	var mu sync.Mutex
	var seen []req

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, req{r.Header.Get("Referer"), r.Header.Get("Sec-Fetch-Site")})
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))

	for _, p := range []string{"", "second"} {
		resp, _ := doGet(t, c, url+p)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	if len(seen) != 2 {
		t.Fatalf("요청 %d건", len(seen))
	}
	if seen[0].referer != "" || seen[0].site != "none" {
		t.Errorf("첫 요청 = %+v, want 리퍼러 없음 + none", seen[0])
	}
	if seen[1].referer == "" {
		t.Error("두 번째 요청에 리퍼러가 없음")
	}
	if seen[1].site != "same-origin" {
		t.Errorf("두 번째 요청 sec-fetch-site = %q, want same-origin", seen[1].site)
	}
}

// TestCallerRefererWins는 호출자가 정한 리퍼러를 존중하는지 봅니다.
// 흐름의 의미는 호출자가 아는 것이므로 덮으면 안 됩니다.
func TestCallerRefererWins(t *testing.T) {
	var mu sync.Mutex
	var gotReferer, gotSite string

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		gotReferer, gotSite = r.Header.Get("Referer"), r.Header.Get("Sec-Fetch-Site")
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))

	req, err := http.NewRequestWithContext(t.Context(), "GET", url, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("referer", "https://다른곳.example.com/에서왔음")

	resp, err := c.Do(req)
	if err != nil {
		t.Fatalf("Do: %v", err)
	}
	resp.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(gotReferer, "다른곳.example.com") {
		t.Errorf("리퍼러가 덮임: %q", gotReferer)
	}
	// 리퍼러를 존중했으면 sec-fetch-site도 거기에 맞아야 합니다.
	// 둘이 어긋나면 그 자체가 신호입니다.
	if gotSite != "cross-site" {
		t.Errorf("sec-fetch-site = %q, want cross-site (리퍼러와 일관되게)", gotSite)
	}
}

// TestNoAutoRefererOptionDisablesTracking은 옵션이 실제로 끄는지 봅니다.
func TestNoAutoRefererOptionDisablesTracking(t *testing.T) {
	var mu sync.Mutex
	var seen []string

	_, url := newProbeServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		seen = append(seen, r.Header.Get("Referer"))
		mu.Unlock()
		_, _ = w.Write([]byte("ok"))
	}))

	c := New(Options{InsecureSkipVerify: true, NoAutoReferer: true, Timeout: 30 * time.Second})
	defer c.Close()

	for range 2 {
		resp, _ := doGet(t, c, url)
		resp.Body.Close()
	}

	mu.Lock()
	defer mu.Unlock()
	for i, got := range seen {
		if got != "" {
			t.Errorf("%d번째 요청에 리퍼러가 붙음: %q", i+1, got)
		}
	}
}

// TestRedirectUpdatesRefererToFinalURL은 리다이렉트를 따라간 뒤 최종
// 도착지를 기억하는지 봅니다.
//
// 처음 요청한 주소를 기억하면 다음 리퍼러가 실제로 있었던 곳과 달라집니다.
func TestRedirectUpdatesRefererToFinalURL(t *testing.T) {
	var mu sync.Mutex
	refs := map[string]string{}

	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		refs[r.URL.Path] = r.Header.Get("Referer")
		mu.Unlock()

		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/landed", http.StatusFound)
			return
		}
		_, _ = w.Write([]byte("ok"))
	}))

	resp, _ := doGet(t, c, url+"start")
	resp.Body.Close()
	resp2, _ := doGet(t, c, url+"after")
	resp2.Body.Close()

	mu.Lock()
	defer mu.Unlock()
	if !strings.HasSuffix(refs["/after"], "/landed") {
		t.Errorf("리다이렉트 후 리퍼러 = %q, want .../landed로 끝나야 함", refs["/after"])
	}
}

// TestBrowsingStateIsRaceFree는 여러 고루틴이 함께 써도 안전한지 봅니다.
func TestBrowsingStateIsRaceFree(t *testing.T) {
	c, url := newEngineAServer(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("ok"))
	}))

	var wg sync.WaitGroup
	for i := range 12 {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			resp, err := c.Get(t.Context(), url)
			if err != nil {
				t.Errorf("GET: %v", err)
				return
			}
			resp.Body.Close()
		}(i)
	}
	wg.Wait()
}
