package ja4

import (
	"crypto/tls"
	"net"
	"strings"
	"testing"

	"github.com/nhtakb53/unkongnown/internal/clienthello"
	"github.com/nhtakb53/unkongnown/internal/tap"
)

// captureHello는 실제 TLS 클라이언트를 도청 리스너에 붙여서, 그 클라이언트가
// 보낸 ClientHello를 파싱해 돌려줍니다. 손으로 만든 바이트가 아니라 진짜
// TLS 구현이 만든 메시지로 검증하기 위한 장치입니다.
func captureHello(t *testing.T, cfg *tls.Config) *clienthello.Info {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer ln.Close()
	tapped := &tap.Listener{Listener: ln}

	type result struct {
		info *clienthello.Info
		err  error
	}
	done := make(chan result, 1)

	go func() {
		conn, err := tapped.Accept()
		if err != nil {
			done <- result{err: err}
			return
		}
		defer conn.Close()

		tc := conn.(*tap.Conn)

		// ClientHello 전체가 모일 때까지 읽습니다. 핸드셰이크를 끝까지 진행할
		// 필요는 없습니다 — 우리가 원하는 건 첫 메시지뿐입니다.
		buf := make([]byte, 4096)
		for {
			if info, err := clienthello.Parse(tc.Recorded()); err == nil {
				done <- result{info: info}
				return
			} else if err != clienthello.ErrIncomplete {
				done <- result{err: err}
				return
			}
			if _, err := tc.Read(buf); err != nil {
				done <- result{err: err}
				return
			}
		}
	}()

	// 서버가 응답하지 않으므로 클라이언트 핸드셰이크는 실패합니다. 정상입니다.
	conn, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	defer conn.Close()
	_ = tls.Client(conn, cfg).Handshake()

	r := <-done
	if r.err != nil {
		t.Fatalf("ClientHello 캡처 실패: %v", r.err)
	}
	return r.info
}

func TestParseRealClientHello(t *testing.T) {
	info := captureHello(t, &tls.Config{
		ServerName:         "example.test",
		NextProtos:         []string{"h2", "http/1.1"},
		InsecureSkipVerify: true,
	})

	if !info.HasSNI {
		t.Error("SNI 확장을 감지하지 못함")
	}
	if info.ServerName != "example.test" {
		t.Errorf("ServerName = %q, want %q", info.ServerName, "example.test")
	}
	if len(info.ALPN) != 2 || info.ALPN[0] != "h2" {
		t.Errorf("ALPN = %v, want [h2 http/1.1]", info.ALPN)
	}
	if len(info.CipherSuites) == 0 {
		t.Error("암호 목록이 비어 있음")
	}
	if len(info.SignatureAlgorithms) == 0 {
		t.Error("서명 알고리즘 목록이 비어 있음")
	}

	// Go 클라이언트는 TLS 1.3을 지원하므로 supported_versions에 0x0304가 있어야 합니다.
	var has13 bool
	for _, v := range info.SupportedVersions {
		if v == 0x0304 {
			has13 = true
		}
	}
	if !has13 {
		t.Errorf("supported_versions에 TLS 1.3이 없음: %v", info.SupportedVersions)
	}

	// GREASE는 전부 걸러져 있어야 합니다.
	for _, c := range info.CipherSuites {
		if clienthello.IsGREASE(c) {
			t.Errorf("암호 목록에 GREASE 값이 남아 있음: %04x", c)
		}
	}
	for _, e := range info.Extensions {
		if clienthello.IsGREASE(e) {
			t.Errorf("확장 목록에 GREASE 값이 남아 있음: %04x", e)
		}
	}
}

func TestComputeShape(t *testing.T) {
	info := captureHello(t, &tls.Config{
		ServerName:         "example.test",
		NextProtos:         []string{"h2"},
		InsecureSkipVerify: true,
	})
	fp := Compute(info, TCP)

	parts := strings.Split(fp.JA4, "_")
	if len(parts) != 3 {
		t.Fatalf("JA4는 _로 구분된 3구획이어야 함: %q", fp.JA4)
	}
	if len(parts[0]) != 10 {
		t.Errorf("a 구획은 10자여야 함, got %q (%d자)", parts[0], len(parts[0]))
	}
	if len(parts[1]) != 12 || len(parts[2]) != 12 {
		t.Errorf("해시 구획은 각각 12자여야 함: %q, %q", parts[1], parts[2])
	}
	if !strings.HasPrefix(fp.JA4, "t13d") {
		t.Errorf("TCP + TLS1.3 + SNI 이므로 t13d로 시작해야 함: %q", fp.JA4)
	}
	if fp.ALPNChars != "h2" {
		t.Errorf("ALPNChars = %q, want h2", fp.ALPNChars)
	}

	// JA4R은 4구획(a, 암호, 확장, 서명알고리즘)입니다.
	if got := len(strings.Split(fp.JA4R, "_")); got != 4 {
		t.Errorf("JA4R은 4구획이어야 함, got %d: %q", got, fp.JA4R)
	}
}

// TestComputeDeterministic은 같은 클라이언트 설정이면 항상 같은 JA4가 나오는지
// 확인합니다. GREASE 필터링과 정렬이 제대로 되지 않으면 여기서 깨집니다.
func TestComputeDeterministic(t *testing.T) {
	cfg := func() *tls.Config {
		return &tls.Config{
			ServerName:         "example.test",
			NextProtos:         []string{"h2", "http/1.1"},
			InsecureSkipVerify: true,
		}
	}

	first := Compute(captureHello(t, cfg()), TCP)
	for i := range 4 {
		got := Compute(captureHello(t, cfg()), TCP)
		if got.JA4 != first.JA4 {
			t.Fatalf("%d번째 연결에서 JA4가 달라짐:\n  %s\n  %s", i+2, first.JA4, got.JA4)
		}
		if got.JA4R != first.JA4R {
			t.Fatalf("%d번째 연결에서 JA4R이 달라짐:\n  %s\n  %s", i+2, first.JA4R, got.JA4R)
		}
	}
	t.Logf("Go 클라이언트 JA4  = %s", first.JA4)
	t.Logf("Go 클라이언트 JA4R = %s", first.JA4R)
}

func TestALPNChars(t *testing.T) {
	tests := []struct {
		alpn []string
		want string
	}{
		{nil, "00"},
		{[]string{}, "00"},
		{[]string{""}, "00"},
		{[]string{"h2"}, "h2"},
		{[]string{"http/1.1"}, "h1"},
		{[]string{"h3"}, "h3"},
		// 첫 값만 봅니다.
		{[]string{"http/1.1", "h2"}, "h1"},
	}
	for _, tt := range tests {
		if got := alpnChars(tt.alpn); got != tt.want {
			t.Errorf("alpnChars(%v) = %q, want %q", tt.alpn, got, tt.want)
		}
	}
}

func TestIsGREASE(t *testing.T) {
	grease := []uint16{0x0a0a, 0x1a1a, 0x2a2a, 0x3a3a, 0x4a4a, 0x5a5a,
		0x6a6a, 0x7a7a, 0x8a8a, 0x9a9a, 0xaaaa, 0xbaba, 0xcaca, 0xdada, 0xeaea, 0xfafa}
	for _, v := range grease {
		if !clienthello.IsGREASE(v) {
			t.Errorf("%04x는 GREASE여야 함", v)
		}
	}
	// 실제로 쓰이는 값들이 GREASE로 오인되면 안 됩니다.
	real := []uint16{0x1301, 0x1302, 0x1303, 0xc02b, 0xc02f, 0x002f, 0x0035, 0xff01, 0x000d}
	for _, v := range real {
		if clienthello.IsGREASE(v) {
			t.Errorf("%04x는 GREASE가 아니어야 함", v)
		}
	}
}

func TestVersionCodeUsesSupportedVersions(t *testing.T) {
	// TLS 1.3 클라이언트도 헤더의 legacy_version은 0x0303(TLS 1.2)으로 보냅니다.
	// supported_versions를 보지 않으면 "12"로 잘못 계산됩니다.
	info := &clienthello.Info{
		LegacyVersion:     0x0303,
		SupportedVersions: []uint16{0x0304, 0x0303},
	}
	if got := versionCode(info); got != "13" {
		t.Errorf("versionCode = %q, want 13 (supported_versions를 우선해야 함)", got)
	}

	// 확장이 없는 옛 클라이언트는 헤더 값을 씁니다.
	old := &clienthello.Info{LegacyVersion: 0x0303}
	if got := versionCode(old); got != "12" {
		t.Errorf("versionCode = %q, want 12", got)
	}
}
