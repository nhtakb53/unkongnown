package clienthello_test

import (
	"encoding/binary"
	"testing"

	"github.com/nhtakb53/unkongnown/internal/clienthello"
	"github.com/nhtakb53/unkongnown/internal/ja4"
)

// GREASE가 어느 목록에서든 걸러지는지 봅니다.
//
// # 왜 서명 알고리즘까지 보는가
//
// Chrome 152부터 signature_algorithms 맨 앞에 연결마다 다른 GREASE 값이
// 들어옵니다. 이 목록은 JA4가 정렬하지 않고 그대로 해시하므로, 걸러내지
// 않으면 같은 Chrome끼리도 JA4_c가 매번 달라집니다. 실제로 그렇게 되어
// 사람이 뜬 골든과 엔진의 JA4가 어긋났고, 그것이 자동화 흔적처럼
// 보였습니다. 152 이전에는 이 목록에 GREASE가 없어 드러나지 않았습니다.

func u16(v uint16) []byte { return []byte{byte(v >> 8), byte(v)} }

func vec16(b []byte) []byte { return append(u16(uint16(len(b))), b...) }

func u16list(vs ...uint16) []byte {
	var out []byte
	for _, v := range vs {
		out = append(out, u16(v)...)
	}
	return out
}

func ext(typ uint16, body []byte) []byte {
	return append(u16(typ), vec16(body)...)
}

// hello는 최소한의 TLS 1.3 ClientHello 레코드를 만듭니다.
func hello(ciphers []uint16, sigAlgs []uint16, greaseExt uint16) []byte {
	var body []byte
	body = append(body, u16(0x0303)...)      // legacy_version
	body = append(body, make([]byte, 32)...) // random
	body = append(body, 0x00)                // legacy_session_id (빈 값)
	body = append(body, vec16(u16list(ciphers...))...)
	body = append(body, 0x01, 0x00) // compression: null

	var exts []byte
	exts = append(exts, ext(greaseExt, nil)...)
	exts = append(exts, ext(0x002b, append([]byte{0x02}, u16(0x0304)...))...) // supported_versions
	exts = append(exts, ext(0x000d, vec16(u16list(sigAlgs...)))...)           // signature_algorithms
	exts = append(exts, ext(0xff01, []byte{0x00})...)                         // renegotiation_info
	body = append(body, vec16(exts)...)

	hs := append([]byte{0x01, byte(len(body) >> 16), byte(len(body) >> 8), byte(len(body))}, body...)
	rec := []byte{0x16, 0x03, 0x01}
	rec = append(rec, u16(uint16(len(hs)))...)
	return append(rec, hs...)
}

func TestParseDropsGREASEEverywhere(t *testing.T) {
	info, err := clienthello.Parse(hello(
		[]uint16{0x2a2a, 0x1301, 0x1302},
		[]uint16{0x7a7a, 0x0403, 0x0804}, // Chrome 152 모양: GREASE가 맨 앞
		0x9a9a,
	))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	for name, list := range map[string][]uint16{
		"cipher_suites":        info.CipherSuites,
		"extensions":           info.Extensions,
		"signature_algorithms": info.SignatureAlgorithms,
	} {
		for _, v := range list {
			if clienthello.IsGREASE(v) {
				t.Errorf("%s에 GREASE %04x가 남아 있음: %v", name, v, list)
			}
		}
	}

	// 걸러낸 뒤에도 원래 순서는 지켜야 합니다. JA4는 이 목록을 정렬하지 않습니다.
	want := []uint16{0x0403, 0x0804}
	if len(info.SignatureAlgorithms) != len(want) {
		t.Fatalf("signature_algorithms = %04x, want %04x", info.SignatureAlgorithms, want)
	}
	for i := range want {
		if info.SignatureAlgorithms[i] != want[i] {
			t.Errorf("signature_algorithms[%d] = %04x, want %04x", i, info.SignatureAlgorithms[i], want[i])
		}
	}
	// GREASE 확장은 개수에도 들어가지 않습니다 (JA4 명세: 어디서 보이든 무시).
	if len(info.Extensions) != 3 {
		t.Errorf("extensions = %04x, want 3개", info.Extensions)
	}
}

// TestJA4IgnoresSigAlgGREASE는 GREASE 값만 다른 두 ClientHello의 JA4가
// 같은지 봅니다. Chrome 152가 연결마다 하는 일이 정확히 이것입니다.
func TestJA4IgnoresSigAlgGREASE(t *testing.T) {
	var fps []string
	for _, g := range []uint16{0x7a7a, 0xdada, 0xbaba} {
		info, err := clienthello.Parse(hello(
			[]uint16{0x0a0a, 0x1301}, []uint16{g, 0x0403, 0x0804}, 0x3a3a))
		if err != nil {
			t.Fatalf("Parse: %v", err)
		}
		fps = append(fps, ja4.Compute(info, ja4.TCP).JA4)
	}
	for _, fp := range fps[1:] {
		if fp != fps[0] {
			t.Errorf("GREASE 값만 다른데 JA4가 갈림:\n  %s\n  %s", fps[0], fp)
		}
	}
	t.Logf("JA4 %s (GREASE 3종 모두 동일)", fps[0])
}

// 테스트 빌더가 진짜 길이를 쓰는지 스스로 확인합니다.
func TestHelloBuilderLengthsAreConsistent(t *testing.T) {
	b := hello([]uint16{0x1301}, []uint16{0x0403}, 0x0a0a)
	if got := int(binary.BigEndian.Uint16(b[3:5])); got != len(b)-5 {
		t.Fatalf("레코드 길이 %d, 실제 %d", got, len(b)-5)
	}
}
