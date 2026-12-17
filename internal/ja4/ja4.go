// Package ja4는 파싱된 ClientHello로부터 JA4 TLS 클라이언트 지문을 계산합니다.
//
// JA4 명세: https://github.com/FoxIO-LLC/ja4 (JA4 자체는 BSD 3-Clause)
//
// 형식:
//
//	t13d1516h2_8daaf6152771_e5627efa2ab1
//	└───a────┘ └────b─────┘ └────c─────┘
//
//	a: (프로토콜)(TLS버전)(SNI)(암호개수)(확장개수)(ALPN 앞뒤글자)
//	b: 정렬된 암호 목록의 SHA256 앞 12자
//	c: 정렬된 확장 목록 + "_" + 서명알고리즘의 SHA256 앞 12자
//
// JA4가 JA3를 대체한 핵심 이유는 정렬입니다. Chrome 110이 ClientHello의 확장
// 순서를 랜덤화하면서 JA3는 같은 브라우저에서도 매번 다른 해시를 뱉게 됐지만,
// JA4는 정렬 후 해싱하므로 안정적입니다.
package ja4

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"sort"
	"strings"

	"github.com/nhtakb53/unkongnown/internal/clienthello"
)

// Fingerprint는 하나의 ClientHello에서 계산한 지문들입니다.
type Fingerprint struct {
	// JA4는 해시가 적용된 표준 형태입니다. 공개 JA4 데이터베이스나
	// 안티봇 벤더가 비교하는 값이 이것입니다.
	JA4 string `json:"ja4"`

	// JA4R은 해시 전의 원본 형태입니다. 해시는 "다르다"만 알려주지만
	// 이쪽은 "어떤 암호/확장이 다른지"를 직접 보여주므로 골든 diff에 씁니다.
	JA4R string `json:"ja4_r"`

	// 아래는 사람이 읽기 위한 분해 값들입니다.
	Protocol       string   `json:"protocol"`
	TLSVersion     string   `json:"tls_version"`
	SNI            string   `json:"sni"`
	CipherCount    int      `json:"cipher_count"`
	ExtensionCount int      `json:"extension_count"`
	ALPNChars      string   `json:"alpn_chars"`
	ServerName     string   `json:"server_name,omitempty"`
	ALPN           []string `json:"alpn,omitempty"`
}

// Transport는 ClientHello가 실려 온 전송 계층입니다.
type Transport byte

const (
	TCP  Transport = 't'
	QUIC Transport = 'q'
	DTLS Transport = 'd'
)

// Compute는 파싱된 ClientHello로부터 JA4 지문을 계산합니다.
func Compute(info *clienthello.Info, transport Transport) Fingerprint {
	ciphers := hexList(info.CipherSuites)
	sortedCiphers := sortedCopy(ciphers)

	// 해시 대상 확장에서는 SNI와 ALPN을 뺍니다. SNI는 접속 도메인마다,
	// ALPN은 협상 대상이라 달라지므로, 남겨두면 같은 브라우저의 지문이 갈라집니다.
	// 다만 개수(extensionCount)에는 그대로 포함합니다.
	var hashable []uint16
	for _, e := range info.Extensions {
		if e == 0x0000 || e == 0x0010 {
			continue
		}
		hashable = append(hashable, e)
	}
	sortedExts := sortedCopy(hexList(hashable))
	sigAlgs := hexList(info.SignatureAlgorithms) // JA4는 서명알고리즘을 정렬하지 않습니다.

	sniChar := "i"
	if info.HasSNI {
		sniChar = "d"
	}

	a := fmt.Sprintf("%c%s%s%02d%02d%s",
		byte(transport),
		versionCode(info),
		sniChar,
		capCount(len(info.CipherSuites)),
		capCount(len(info.Extensions)),
		alpnChars(info.ALPN),
	)

	cipherPart := strings.Join(sortedCiphers, ",")
	extPart := strings.Join(sortedExts, ",")
	sigPart := strings.Join(sigAlgs, ",")

	// c 구획의 해시 입력은 확장 목록이며, 서명알고리즘이 있으면 "_"로 이어 붙입니다.
	extInput := extPart
	if sigPart != "" {
		extInput = extPart + "_" + sigPart
	}

	return Fingerprint{
		JA4:            a + "_" + truncHash(cipherPart) + "_" + truncHash(extInput),
		JA4R:           a + "_" + cipherPart + "_" + extPart + "_" + sigPart,
		Protocol:       string(byte(transport)),
		TLSVersion:     versionCode(info),
		SNI:            sniChar,
		CipherCount:    len(info.CipherSuites),
		ExtensionCount: len(info.Extensions),
		ALPNChars:      alpnChars(info.ALPN),
		ServerName:     info.ServerName,
		ALPN:           info.ALPN,
	}
}

// Raw는 JA4_r 문자열을 구획별로 분해한 결과입니다.
//
// 해시는 "다르다"만 알려주지만, 이 목록들은 "어떤 암호가 더 있고 없는지"를
// 직접 보여줍니다. 골든 비교에서 실제로 쓰이는 건 이쪽입니다.
type Raw struct {
	A          string   // 사람이 읽는 요약 구획 (예: t13d1516h2)
	Ciphers    []string // 정렬된 암호 목록
	Extensions []string // 정렬된 확장 목록 (SNI/ALPN 제외)
	SigAlgs    []string // 서명 알고리즘 (원래 순서)
}

// ParseR은 JA4_r 문자열을 분해합니다.
//
// 형식은 "a_암호_확장_서명알고리즘"으로 밑줄 구분 4구획입니다.
// 각 목록은 콤마로 구분되며, 비어 있을 수 있습니다.
func ParseR(s string) (Raw, error) {
	parts := strings.Split(s, "_")
	if len(parts) != 4 {
		return Raw{}, fmt.Errorf("ja4: JA4_r은 4구획이어야 함, got %d: %q", len(parts), s)
	}
	return Raw{
		A:          parts[0],
		Ciphers:    splitList(parts[1]),
		Extensions: splitList(parts[2]),
		SigAlgs:    splitList(parts[3]),
	}, nil
}

// splitList는 콤마 구분 목록을 자릅니다. 빈 문자열은 빈 슬라이스가 됩니다
// (strings.Split은 빈 문자열에 대해 [""]를 돌려주므로 그대로 쓸 수 없습니다).
func splitList(s string) []string {
	if s == "" {
		return nil
	}
	return strings.Split(s, ",")
}

// truncHash는 SHA256을 계산해 hex 앞 12자를 돌려줍니다.
// 목록이 비어 있으면 명세대로 "000000000000"을 씁니다.
func truncHash(s string) string {
	if s == "" {
		return "000000000000"
	}
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:])[:12]
}

// versionCode는 JA4의 두 글자 버전 코드를 돌려줍니다.
//
// 반드시 supported_versions 확장에서 최고 버전을 읽어야 합니다. TLS 1.3에서도
// ClientHello 헤더의 버전 필드는 중간 장비 호환 때문에 0x0303(TLS 1.2)으로
// 고정되어 있기 때문입니다. 확장이 없는 옛 클라이언트만 헤더 값을 씁니다.
func versionCode(info *clienthello.Info) string {
	best := info.LegacyVersion
	if len(info.SupportedVersions) > 0 {
		best = 0
		for _, v := range info.SupportedVersions {
			if v > best {
				best = v
			}
		}
	}

	switch best {
	case 0x0304:
		return "13"
	case 0x0303:
		return "12"
	case 0x0302:
		return "11"
	case 0x0301:
		return "10"
	case 0x0300:
		return "s3"
	case 0x0002:
		return "s2"
	case 0xfeff:
		return "d1"
	case 0xfefd:
		return "d2"
	case 0xfefc:
		return "d3"
	default:
		return "00"
	}
}

// alpnChars는 첫 ALPN 값의 앞뒤 글자를 돌려줍니다.
// "h2" -> "h2", "http/1.1" -> "h1", 없으면 "00".
func alpnChars(alpn []string) string {
	if len(alpn) == 0 || alpn[0] == "" {
		return "00"
	}
	v := alpn[0]
	first, last := v[0], v[len(v)-1]

	// 비영숫자 값은 브라우저에서는 사실상 나오지 않습니다. 명세는 이 경우
	// 첫 바이트의 hex 표현을 쓰도록 하고 있어 그대로 따릅니다.
	if !isAlnum(first) || !isAlnum(last) {
		return hex.EncodeToString([]byte{first})
	}
	return string([]byte{first, last})
}

func isAlnum(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z')
}

// capCount는 개수를 명세상의 두 자리 상한(99)에 맞춥니다.
func capCount(n int) int {
	if n > 99 {
		return 99
	}
	return n
}

// hexList는 값들을 4자리 소문자 hex 문자열로 바꿉니다.
func hexList(vs []uint16) []string {
	out := make([]string, len(vs))
	for i, v := range vs {
		out[i] = fmt.Sprintf("%04x", v)
	}
	return out
}

// sortedCopy는 원본을 건드리지 않고 정렬된 사본을 돌려줍니다.
// 4자리 고정폭 hex라 문자열 정렬이 곧 수치 정렬입니다.
func sortedCopy(in []string) []string {
	out := make([]string, len(in))
	copy(out, in)
	sort.Strings(out)
	return out
}
