package engine

import (
	"bytes"
	"context"
	"net"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/golden"
	"github.com/nhtakb53/unkongnown/internal/navretry"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
	"path/filepath"
	"runtime"
)

// 여기서 고리가 닫힙니다. 앞서 만든 계측 하네스로 우리가 만든 엔진 자신을
// 측정합니다. 도구가 자기 자신을 채점하는 셈입니다.
//
// 커밋된 Chrome 기준선과 비교하므로, 어떤 층에서 무엇이 다른지가 그대로
// 남은 할 일 목록이 됩니다.

// chromeGoldenName은 기준선 파일 이름입니다.
// 경로는 golden.Path가 저장소 루트에서 풀어 줍니다.
// chromeGolden은 이 플랫폼의 기준선입니다. 없으면 mustGoldenPath가
// 물러선 사실을 남깁니다.

// captureSelf는 기본 설정(헤드리스)으로 엔진을 몰아 캡처를 얻습니다.
func captureSelf(t *testing.T, label string) *probe.Capture {
	t.Helper()
	return captureWith(t, label, Options{Headless: true})
}

// captureWith는 주어진 설정으로 엔진을 몰아 계측 페이지를 열고 캡처를 얻습니다.
func captureWith(t *testing.T, label string, opts Options) *probe.Capture {
	t.Helper()
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	cert, err := selfsign.Certificate("localhost", "127.0.0.1", "::1")
	if err != nil {
		t.Fatalf("인증서: %v", err)
	}
	col := &probe.Collector{Label: label, RequireJS: true}
	srv := &probe.Server{
		Addr:             "127.0.0.1:0",
		Cert:             cert,
		Handler:          col.Handler(),
		HandshakeTimeout: 15 * time.Second,
	}
	if err := srv.Listen(); err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve() }()
	t.Cleanup(func() { _ = srv.Close() })

	// 127.0.0.1이 아니라 localhost로 붙습니다. 도메인 이름이라야 SNI가
	// 실려서 기준선(사람이 연 Chrome)과 같은 조건이 됩니다.
	_, port, err := net.SplitHostPort(srv.BoundAddr().String())
	if err != nil {
		t.Fatalf("주소 분해: %v", err)
	}
	pageURL := "https://localhost:" + port + "/"

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	// 계측 서버가 자체 서명 인증서를 쓰므로 이 두 가지는 항상 필요합니다.
	opts.IgnoreCertErrors = true
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}

	s, err := Open(ctx, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })

	err = navretry.Do(
		func() error { return s.Navigate(ctx, pageURL) },
		func(e error) {
			t.Logf("⚠ 우리 프로브 서버로 가는 이동이 한 번 튀어 다시 겁니다: %v", e)
		},
	)
	if err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	c, err := col.WaitTimeout(45 * time.Second)
	if err != nil {
		t.Fatalf("캡처를 받지 못함: %v", err)
	}
	if c.JS == nil {
		t.Fatal("JS 결과가 없음")
	}
	return c
}

// TestEngineLeavesNoLayer3Trace는 엔진으로 몬 브라우저가 3층 프로브에
// 걸리지 않는지 확인합니다. 이 프로젝트의 핵심 가설입니다.
func TestEngineLeavesNoLayer3Trace(t *testing.T) {
	c := captureSelf(t, "unkongnown Engine B")

	for _, name := range []string{"cdp.error_stack_getter", "cdp.proto_proxy_trap", "cdp.prepare_stack_trace"} {
		if v := c.JS.Probes[name]; v == true {
			t.Errorf("%s가 발동함 — 엔진이 어딘가에서 Runtime 도메인을 켰습니다", name)
		}
	}
	t.Logf("3층 흔적 없음 (프로브 %d개 수집)", len(c.JS.Probes))
}

// TestEngineLeavesNoLayer2Trace는 자동화 도구의 전역 흔적이 없는지 봅니다.
//
// 격리 세계에서만 평가하므로 페이지의 전역에는 아무것도 남지 않아야 합니다.
// Playwright의 __pwInitScripts가 여기서 걸리는 부류입니다.
func TestEngineLeavesNoLayer2Trace(t *testing.T) {
	c := captureSelf(t, "unkongnown Engine B")

	for _, key := range []string{
		"automation.known_globals",
		"automation.suspicious_globals",
		"automation.suspicious_document_keys",
	} {
		v, ok := c.JS.Probes[key]
		if !ok {
			t.Errorf("프로브 %s가 없음", key)
			continue
		}
		list, _ := v.([]any)
		if len(list) > 0 {
			t.Errorf("%s에 흔적이 남음: %v", key, list)
		}
	}

	// navigator.webdriver는 WebDriver 세션에서만 참이 됩니다.
	// CDP 직결이므로 거짓이어야 합니다.
	if v := c.JS.Probes["navigator.webdriver"]; v == true {
		t.Error("navigator.webdriver가 참 — WebDriver 경로를 타고 있습니다")
	}
	// 그리고 그것이 JS로 덮어쓴 값이 아니라 네이티브 getter여야 합니다.
	if v := c.JS.Probes["webdriver.descriptor"]; v != "native-getter" {
		t.Errorf("webdriver.descriptor = %v, want native-getter", v)
	}
}

// TestEngineMatchesChromeTLS는 0층이 정품 Chrome과 같은지 확인합니다.
//
// 실제 Chrome 바이너리를 몰기 때문에 TLS 스택이 그대로이고, 따라서 JA4의
// 암호·확장 해시가 사람이 직접 연 Chrome과 일치해야 합니다.
func TestEngineMatchesChromeTLS(t *testing.T) {
	c := captureSelf(t, "unkongnown Engine B")

	want, err := golden.Load(mustGoldenPath(t))
	if err != nil {
		t.Skipf("골든 기준선을 읽을 수 없어 건너뜁니다: %v", err)
	}

	if got, w := c.Network.JA4.JA4, want.Network.JA4.JA4; got != w {
		t.Errorf("JA4 불일치\n  기준선  %s\n  엔진    %s", w, got)
	}
	if got, w := c.HTTP2.Akamai, want.HTTP2.Akamai; got != w {
		t.Errorf("HTTP/2 지문 불일치\n  기준선  %s\n  엔진    %s", w, got)
	}
	t.Logf("JA4  %s", c.Network.JA4.JA4)
	t.Logf("h2   %s", c.HTTP2.Akamai)
}

// TestEngineGoldenDiff는 기준선과의 전체 차이를 남깁니다.
//
// 실패시키지 않습니다. 헤드리스라서 당연히 다른 항목(창 크기, GPU 렌더러)이
// 섞여 있기 때문입니다. 목적은 지금 무엇이 남아 있는지를 눈에 보이게 하는 것,
// 즉 다음 할 일 목록을 뽑는 것입니다.
func TestEngineGoldenDiff(t *testing.T) {
	c := captureSelf(t, "unkongnown Engine B")

	want, err := golden.Load(mustGoldenPath(t))
	if err != nil {
		t.Skipf("골든 기준선을 읽을 수 없어 건너뜁니다: %v", err)
	}

	d := golden.Compare(want, c)
	var buf bytes.Buffer
	d.Write(&buf, false)

	t.Logf("기준선 대비 차이 %d개 / 검사 %d개\n%s",
		d.Mismatches(), len(d.Entries), buf.String())
}

// mustGoldenPath는 이 플랫폼의 기준선 경로를 풉니다.
//
// 이 플랫폼 것이 없으면 다른 플랫폼 것으로 물러서는데, 그 사실을
// 반드시 남깁니다. 조용히 물러서면 "이 플랫폼에서 검증됐다"와 "남의
// 기준선과 견줬을 뿐"이 같아 보입니다.
func mustGoldenPath(t *testing.T) string {
	t.Helper()
	p, ownOS, err := golden.ChromePath()
	if err != nil {
		t.Fatalf("골든 경로: %v", err)
	}
	if !ownOS {
		t.Logf("⚠ %s 기준선이 없어 %s로 견줍니다 — 4층 차이는 플랫폼 탓일 수 있습니다",
			runtime.GOOS, filepath.Base(p))
	}
	return p
}
