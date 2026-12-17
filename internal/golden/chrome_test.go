package golden

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 어느 플랫폼의 골든을 고르는가.
//
// 물러서기가 조용하면 "이 플랫폼에서 검증됐다"와 "남의 기준선과
// 견줬을 뿐"이 같아 보입니다. 그 구분이 실제로 서는지 봅니다.

func TestChromeName(t *testing.T) {
	cases := map[string]string{
		"darwin":  "chrome-154-darwin.json",
		"windows": "chrome-154-windows.json",
		"linux":   "chrome-154-linux.json",
	}
	for goos, want := range cases {
		if got := ChromeName(goos); got != want {
			t.Errorf("ChromeName(%q) = %q, want %q", goos, got, want)
		}
	}
}

func TestChromePathForPicksOwnPlatform(t *testing.T) {
	dir := t.TempDir()
	for _, n := range []string{"chrome-154-darwin.json", "chrome-154-windows.json"} {
		mustTouch(t, filepath.Join(dir, n))
	}

	for _, goos := range []string{"darwin", "windows"} {
		p, ownOS, err := chromePathFor(goos, dir)
		if err != nil {
			t.Fatalf("%s: %v", goos, err)
		}
		if !ownOS {
			t.Errorf("%s: 제 것이 있는데 물러섰습니다: %s", goos, p)
		}
		if filepath.Base(p) != ChromeName(goos) {
			t.Errorf("%s: %s를 골랐습니다", goos, filepath.Base(p))
		}
	}
}

func TestChromePathForFallsBackAndSaysSo(t *testing.T) {
	// 리눅스 기준선이 아직 없습니다. 비교를 건너뛰면 그 플랫폼에서는
	// 아무것도 검증되지 않으므로 물러섭니다 — 다만 조용히는 아닙니다.
	dir := t.TempDir()
	mustTouch(t, filepath.Join(dir, "chrome-154-darwin.json"))

	p, ownOS, err := chromePathFor("linux", dir)
	if err != nil {
		t.Fatalf("물러서지 못했습니다: %v", err)
	}
	if ownOS {
		t.Error("남의 것을 쓰면서 제 것이라고 합니다")
	}
	if filepath.Base(p) != "chrome-154-darwin.json" {
		t.Errorf("엉뚱한 것으로 물러섰습니다: %s", filepath.Base(p))
	}
}

func TestChromePathForFailsWhenNothingIsThere(t *testing.T) {
	// 물러설 곳까지 없으면 조용히 빈 경로를 돌려주면 안 됩니다.
	// 그러면 호출자가 없는 파일을 읽으며 엉뚱한 오류를 봅니다.
	_, _, err := chromePathFor("linux", t.TempDir())
	if err == nil {
		t.Fatal("아무것도 없는데 성공했습니다")
	}
	for _, want := range []string{"chrome-154-linux.json", "chrome-154-darwin.json"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("무엇을 찾았는지 안 밝힙니다 (%s 없음): %v", want, err)
		}
	}
}

func TestChromePathUsesRealGoldens(t *testing.T) {
	// 저장소에 실제로 있는 것으로도 한 번 돕니다. 위 시험들은 임시
	// 디렉터리라, 파일 이름이 실제와 어긋나도 통과합니다.
	p, _, err := ChromePath()
	if err != nil {
		t.Fatalf("ChromePath: %v", err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Errorf("고른 골든이 없습니다: %v", err)
	}
	if _, err := Load(p); err != nil {
		t.Errorf("고른 골든을 못 읽습니다: %v", err)
	}
}

func mustTouch(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
}
