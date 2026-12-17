package unktest

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
)

const fixture = `<!doctype html><html><head><title>증거 시험</title></head>
<body>
<h1 id="title">안녕</h1>
<img src="/없는이미지.png">
<script>
setTimeout(() => { throw new Error("일부러 낸 오류"); }, 20);
</script>
</body></html>`

func newFixture(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(fixture))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// runFailing은 일부러 실패한 세션을 돌리고 증거 디렉터리를 돌려줍니다.
func runFailing(t *testing.T, opts Options, body func(*Session)) string {
	t.Helper()

	dir := t.TempDir()
	opts.ArtifactDir = dir
	name := t.Name() + "/실패흉내"

	f := runFake(t, name, func(f *fakeT) {
		s := New(f, opts)
		body(s)
		f.Fail() // 증거 저장 경로를 타게 합니다.
	})
	if !f.Failed() {
		t.Fatal("가짜 T가 실패로 표시되지 않음")
	}
	return filepath.Join(dir, safeName(name))
}

func TestArtifactsSavedOnFailure(t *testing.T) {
	url := newFixture(t)

	base := runFailing(t, Options{Engine: engine.Options{Headless: true}}, func(s *Session) {
		if err := s.Navigate(s.Context(), url); err != nil {
			s.Logf("이동 실패: %v", err)
			return
		}
		s.Logf("첫 단계 통과")
		_ = s.WaitFor(s.Context(), "#title")
		s.Logf("제목 확인함")
	})

	for _, name := range []string{"screen.png", "page.html", "summary.txt"} {
		p := filepath.Join(base, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Errorf("%s가 없음: %v", name, err)
			continue
		}
		if info.Size() == 0 {
			t.Errorf("%s가 비어 있음", name)
		}
	}

	// 사진이 진짜 PNG인지 확인합니다. 크기만 보면 오류 문구도 통과합니다.
	png, err := os.ReadFile(filepath.Join(base, "screen.png"))
	if err == nil && !strings.HasPrefix(string(png), "\x89PNG") {
		t.Error("screen.png가 PNG가 아님")
	}

	html, err := os.ReadFile(filepath.Join(base, "page.html"))
	if err == nil && !strings.Contains(string(html), `id="title"`) {
		t.Errorf("page.html에 페이지 내용이 없음: %.120s", html)
	}

	summary, err := os.ReadFile(filepath.Join(base, "summary.txt"))
	if err != nil {
		t.Fatalf("summary.txt: %v", err)
	}
	s := string(summary)
	for _, want := range []string{"증거 시험", url, "첫 단계 통과", "제목 확인함"} {
		if !strings.Contains(s, want) {
			t.Errorf("summary.txt에 %q가 없음\n---\n%s", want, s)
		}
	}
}

// TestNoArtifactsOnSuccess는 성공한 테스트가 디스크를 더럽히지 않는지 봅니다.
func TestNoArtifactsOnSuccess(t *testing.T) {
	url := newFixture(t)
	dir := t.TempDir()

	f := runFake(t, t.Name()+"/성공흉내", func(f *fakeT) {
		s := New(f, Options{
			Engine:      engine.Options{Headless: true},
			ArtifactDir: dir,
		})
		if err := s.Navigate(s.Context(), url); err != nil {
			f.Fatalf("Navigate: %v", err)
		}
	})
	if f.Failed() {
		t.Fatalf("세션이 실패함: %s", f.output())
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(entries) != 0 {
		t.Errorf("성공했는데 증거가 %d건 남음: %v", len(entries), entries)
	}
}

// TestKeepOnSuccessSavesAnyway는 옵션을 켜면 성공해도 남는지 봅니다.
func TestKeepOnSuccessSavesAnyway(t *testing.T) {
	url := newFixture(t)
	dir := t.TempDir()

	name := t.Name() + "/성공흉내"
	f := runFake(t, name, func(f *fakeT) {
		s := New(f, Options{
			Engine:        engine.Options{Headless: true},
			ArtifactDir:   dir,
			KeepOnSuccess: true,
		})
		if err := s.Navigate(s.Context(), url); err != nil {
			f.Fatalf("Navigate: %v", err)
		}
	})
	if f.Failed() {
		t.Fatalf("세션이 실패함: %s", f.output())
	}

	base := filepath.Join(dir, safeName(name))
	if _, err := os.Stat(filepath.Join(base, "summary.txt")); err != nil {
		t.Errorf("KeepOnSuccess인데 증거가 없음: %v", err)
	}
}

// TestNetworkErrorsAreCollected는 Log 도메인 수집이 실제로 도는지 봅니다.
// 픽스처에 없는 이미지가 있으므로 404가 잡혀야 합니다.
func TestNetworkErrorsAreCollected(t *testing.T) {
	url := newFixture(t)

	base := runFailing(t, Options{Engine: engine.Options{Headless: true}}, func(s *Session) {
		_ = s.Navigate(s.Context(), url)
		_ = s.WaitFor(s.Context(), "#title")
		// 로그가 도착할 틈을 줍니다.
		time.Sleep(500 * time.Millisecond)
	})

	summary, err := os.ReadFile(filepath.Join(base, "summary.txt"))
	if err != nil {
		t.Fatalf("summary.txt: %v", err)
	}
	if !strings.Contains(string(summary), "네트워크 오류") {
		t.Errorf("404가 기록되지 않음\n---\n%s", summary)
	}
	if !strings.Contains(string(summary), "404") {
		t.Errorf("404 문구가 없음\n---\n%s", summary)
	}
}

// TestJSErrorsOptIn은 옵트인일 때만 JS 오류가 잡히는지 봅니다.
//
// 기본값에서 잡히면 안 됩니다 — 페이지에 노출되는 대가를 몰래 치르게
// 되기 때문입니다.
func TestJSErrorsOptIn(t *testing.T) {
	url := newFixture(t)

	read := func(t *testing.T, capture bool) string {
		t.Helper()
		base := runFailing(t, Options{
			Engine:          engine.Options{Headless: true},
			CaptureJSErrors: capture,
		}, func(s *Session) {
			_ = s.Navigate(s.Context(), url)
			_ = s.WaitFor(s.Context(), "#title")
			time.Sleep(500 * time.Millisecond)
		})
		b, err := os.ReadFile(filepath.Join(base, "summary.txt"))
		if err != nil {
			t.Fatalf("summary.txt: %v", err)
		}
		return string(b)
	}

	t.Run("꺼짐", func(t *testing.T) {
		s := read(t, false)
		if strings.Contains(s, "일부러 낸 오류") {
			t.Errorf("옵트인하지 않았는데 JS 오류가 잡힘\n---\n%s", s)
		}
		if !strings.Contains(s, "수집 안 함") {
			t.Errorf("수집하지 않았다는 안내가 없음\n---\n%s", s)
		}
	})

	t.Run("켜짐", func(t *testing.T) {
		s := read(t, true)
		if !strings.Contains(s, "일부러 낸 오류") {
			t.Errorf("옵트인했는데 JS 오류가 안 잡힘\n---\n%s", s)
		}
	})
}

// TestJSErrorsHookIsInvisibleWithoutOptIn은 기본값에서 페이지가 우리를
// 보지 못하는지 확인합니다. 옵트인의 대가가 옵트인에만 붙어야 합니다.
func TestJSErrorsHookIsInvisibleWithoutOptIn(t *testing.T) {
	url := newFixture(t)

	probe := func(t *testing.T, capture bool) bool {
		t.Helper()
		s := New(t, Options{
			Engine:          engine.Options{Headless: true},
			CaptureJSErrors: capture,
			ArtifactDir:     t.TempDir(),
		})
		if err := s.Navigate(s.Context(), url); err != nil {
			t.Fatalf("Navigate: %v", err)
		}
		var res struct {
			Result struct {
				Value bool `json:"value"`
			} `json:"result"`
		}
		err := s.Conn().Call(s.Context(), s.SessionID(), "Runtime.evaluate", map[string]any{
			"expression":    `"__wkErrors" in globalThis`,
			"returnByValue": true,
		}, &res)
		if err != nil {
			t.Fatalf("탐지 평가: %v", err)
		}
		return res.Result.Value
	}

	if probe(t, false) {
		t.Error("기본값인데 페이지에서 __wkErrors가 보임")
	}
	if !probe(t, true) {
		t.Error("옵트인했는데 훅이 안 걸림 — 측정이 틀렸거나 훅이 안 돎")
	}
}

// TestArtifactDirFromEnv는 환경변수로 위치를 바꿀 수 있는지 봅니다.
// CI에서 아티팩트를 한 곳에 모으는 데 씁니다.
func TestArtifactDirFromEnv(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("UNKONGNOWN_ARTIFACTS", dir)

	if got := artifactDir(""); got != dir {
		t.Errorf("artifactDir(\"\") = %q, want %q", got, dir)
	}
	// 명시 지정이 환경변수를 이겨야 합니다.
	if got := artifactDir("/명시"); got != "/명시" {
		t.Errorf("명시 지정이 무시됨: %q", got)
	}
}

func TestSafeName(t *testing.T) {
	tests := map[string]string{
		"TestFoo":         "TestFoo",
		"TestFoo/하위":      "TestFoo_하위",
		"TestFoo/a b":     "TestFoo_a_b",
		"TestFoo/x:y":     "TestFoo_x_y",
		"TestFoo/와일드*카드?": "TestFoo_와일드_카드_",
	}
	for in, want := range tests {
		if got := safeName(in); got != want {
			t.Errorf("safeName(%q) = %q, want %q", in, got, want)
		}
	}
}
