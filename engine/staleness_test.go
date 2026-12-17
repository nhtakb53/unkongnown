package engine

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/golden"
)

// TestGoldenIsNotStale는 골든이 지금 설치된 Chrome에서 뜬 것인지 봅니다.
//
// # 왜 실패로 다루는가
//
// 골든은 특정 Chrome 버전의 지문입니다. Chrome이 올라가면 지문이
// 달라집니다 — Chrome 151은 이전에 없던 ML-DSA 서명 알고리즘을 보냅니다.
//
// Chrome은 조용히 자동 업데이트됩니다. 그러면 낡은 골든과 계속 비교하게
// 되고, 차이가 나면 "우리 엔진이 틀렸나"를 먼저 의심하게 됩니다. 기준선이
// 낡은 것이 원인인데도 그렇습니다. 그 헛수고를 막는 것이 이 검사입니다.
//
// major만 봅니다. Chrome은 몇 주에 한 번 패치를 내는데 그때마다 다시
// 뜨라고 하면 아무도 안 지킵니다. 지문이 실제로 움직이는 단위는 major입니다.
func TestGoldenIsNotStale(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저에 물어보므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	installed, err := browser.DetectVersion(context.Background(), "")
	if err != nil {
		t.Fatalf("설치된 버전 확인: %v", err)
	}

	path, ownOS, err := golden.ChromePath()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	if !ownOS {
		// 남의 플랫폼 골든이라도 Chrome 버전은 같은 축입니다.
		// 낡았는지는 그대로 물어볼 수 있습니다.
		t.Logf("이 플랫폼 기준선이 없어 %s로 봅니다", filepath.Base(path))
	}
	g, err := golden.Load(path)
	if err != nil {
		t.Fatalf("골든을 읽지 못했습니다 (%s): %v", path, err)
	}

	goldenMajor := g.BrowserMajor()
	if goldenMajor == 0 {
		t.Fatalf("골든에서 브라우저 버전을 읽지 못했습니다 (%s)", path)
	}

	t.Logf("골든 Chrome %d · 설치됨 %s", goldenMajor, installed)

	if goldenMajor != installed.Major {
		t.Errorf(`골든이 낡았습니다.

  골든    Chrome %d
  설치됨  %s

Chrome이 올라가면 TLS 확장이나 HTTP/2 설정이 달라져 지문이 바뀝니다.
이 상태로 비교하면 엔진이 멀쩡해도 차이가 납니다.

  make golden      사람이 직접 브라우저에서 다시 뜹니다 (수동)
  make selfcheck   엔진으로 다시 뜬 뒤 비교합니다`,
			goldenMajor, installed)
	}
}

// TestGoldensAgreeOnBrowserVersion은 골든들이 같은 Chrome에서 나왔는지
// 봅니다.
//
// 기준선과 엔진 캡처가 서로 다른 Chrome에서 나오면, 둘을 비교해 나온
// 차이가 엔진 때문인지 버전 때문인지 알 수 없습니다.
func TestGoldensAgreeOnBrowserVersion(t *testing.T) {
	base, err := golden.Dir()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}

	// 브라우저로 뜬 것만 봅니다. Go 표준 클라이언트와 Engine A는
	// 브라우저가 아니라 버전이라는 개념이 없습니다.
	//
	// Chrome 골든은 플랫폼마다 따로라, 이 플랫폼 것이 없으면 물러선
	// 것을 씁니다. 없는 파일을 읽으려 들면 그 플랫폼에서 이 검사가
	// 통째로 죽습니다.
	chrome, _, err := golden.ChromePath()
	if err != nil {
		t.Fatalf("Chrome 골든: %v", err)
	}
	files := []string{chrome, filepath.Join(base, "engine.json")}

	majors := map[string]int{}
	for _, path := range files {
		name := filepath.Base(path)
		g, err := golden.Load(path)
		if err != nil {
			t.Fatalf("%s를 읽지 못했습니다: %v", name, err)
		}
		m := g.BrowserMajor()
		if m == 0 {
			t.Errorf("%s에서 브라우저 버전을 읽지 못함", name)
			continue
		}
		majors[name] = m
	}

	var first string
	for name, m := range majors {
		if first == "" {
			first = name
			continue
		}
		if m != majors[first] {
			t.Errorf("골든들의 Chrome 버전이 다릅니다: %s=%d, %s=%d — "+
				"둘을 비교해 나온 차이를 엔진 탓으로 볼 수 없습니다",
				first, majors[first], name, m)
		}
	}
}
