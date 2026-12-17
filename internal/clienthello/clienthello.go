// Package clienthello는 TLS ClientHello 메시지의 raw 바이트를 파싱합니다.
//
// ClientHello는 암호화 키가 협상되기 전에 오가므로 평문입니다. 그래서 소켓에서
// 그대로 읽어 해석할 수 있고, 여기서 뽑아낸 값들이 JA4 지문의 재료가 됩니다.
//
// 파서는 GREASE(RFC 8701) 값을 걸러냅니다. Chrome은 매 연결마다 랜덤한 GREASE
// 값을 섞어 보내므로, 걸러내지 않으면 같은 브라우저인데도 지문이 매번 달라집니다.
package clienthello

import (
	"encoding/binary"
	"errors"
)

// ErrIncomplete는 아직 ClientHello 전체가 도착하지 않았다는 뜻입니다.
// 호출자는 소켓에서 더 읽은 뒤 다시 시도하면 됩니다.
var ErrIncomplete = errors.New("clienthello: 데이터가 아직 부족함")

// ErrNotClientHello는 바이트가 TLS 핸드셰이크 ClientHello가 아니라는 뜻입니다
// (예: 평문 HTTP 요청이 들어온 경우).
var ErrNotClientHello = errors.New("clienthello: TLS ClientHello가 아님")

// TLS 확장 번호 중 우리가 따로 해석하는 것들.
const (
	extServerName          uint16 = 0x0000
	extALPN                uint16 = 0x0010
	extSupportedVersions   uint16 = 0x002b
	extSignatureAlgorithms uint16 = 0x000d
)

const (
	recordTypeHandshake  byte = 0x16
	handshakeTypeCliHllo byte = 0x01
)

// Info는 ClientHello에서 뽑아낸, 지문 계산에 필요한 값들입니다.
//
// CipherSuites와 Extensions는 GREASE를 제외한 채 브라우저가 보낸 원래 순서로
// 담깁니다. JA4는 이들을 정렬해서 쓰지만, 원래 순서는 디버깅에 쓸모가 있습니다.
type Info struct {
	// LegacyVersion은 ClientHello 헤더의 버전 필드입니다. TLS 1.3에서는
	// 중간 장비 호환 때문에 항상 0x0303(TLS 1.2)으로 고정되어 있어서,
	// 실제 최고 버전은 SupportedVersions를 봐야 합니다.
	LegacyVersion uint16

	CipherSuites []uint16 // GREASE 제외
	Extensions   []uint16 // GREASE 제외, 등장 순서

	HasSNI     bool
	ServerName string

	ALPN []string // 예: ["h2", "http/1.1"]

	SupportedVersions   []uint16 // GREASE 제외
	SignatureAlgorithms []uint16 // GREASE 제외, 등장 순서 유지 (JA4는 이건 정렬하지 않음)

	// Raw는 파싱에 사용한 핸드셰이크 메시지 원본입니다.
	Raw []byte
}

// IsGREASE는 값이 RFC 8701 GREASE 예약값인지 판정합니다.
//
// GREASE 값은 0x0a0a, 0x1a1a, ... 0xfafa 형태로, 두 바이트가 같고
// 하위 니블이 모두 0xa입니다. Chrome은 서버가 모르는 값을 만나도 정상
// 동작하는지 시험하려고 이런 값을 랜덤하게 섞어 보냅니다.
func IsGREASE(v uint16) bool {
	return v&0x0f0f == 0x0a0a
}

// Parse는 소켓에서 읽은 raw 바이트에서 ClientHello를 파싱합니다.
//
// b는 TCP 연결의 맨 앞부터 시작하는 바이트여야 합니다. 하나의 핸드셰이크
// 메시지가 여러 TLS 레코드에 걸쳐 있어도 알아서 이어붙입니다.
// 아직 메시지가 다 안 왔으면 ErrIncomplete를 돌려주므로, 더 읽고 재시도하면 됩니다.
func Parse(b []byte) (*Info, error) {
	handshake, err := reassemble(b)
	if err != nil {
		return nil, err
	}
	return parseHandshake(handshake)
}

// reassemble은 연속된 TLS 레코드들의 페이로드를 이어붙여 핸드셰이크 메시지
// 하나를 복원합니다.
func reassemble(b []byte) ([]byte, error) {
	var payload []byte

	for {
		// 아직 첫 레코드 헤더(5바이트)도 안 왔으면 더 기다립니다.
		if len(b) < 5 {
			return nil, ErrIncomplete
		}
		if b[0] != recordTypeHandshake {
			return nil, ErrNotClientHello
		}

		recLen := int(binary.BigEndian.Uint16(b[3:5]))
		if len(b) < 5+recLen {
			return nil, ErrIncomplete
		}

		payload = append(payload, b[5:5+recLen]...)
		b = b[5+recLen:]

		// 핸드셰이크 헤더(타입 1 + 길이 3)를 읽을 수 있는지 확인합니다.
		if len(payload) < 4 {
			continue // 다음 레코드가 더 필요합니다.
		}
		if payload[0] != handshakeTypeCliHllo {
			return nil, ErrNotClientHello
		}

		msgLen := int(payload[1])<<16 | int(payload[2])<<8 | int(payload[3])
		if len(payload) >= 4+msgLen {
			return payload[:4+msgLen], nil
		}
		// 메시지가 다음 레코드로 이어집니다. 다음 레코드가 아직 없으면 더 기다립니다.
		if len(b) == 0 {
			return nil, ErrIncomplete
		}
	}
}

func parseHandshake(msg []byte) (*Info, error) {
	info := &Info{Raw: msg}

	// 핸드셰이크 헤더 4바이트를 건너뛴 본문부터 읽습니다.
	c := &cursor{b: msg[4:]}

	var ok bool
	if info.LegacyVersion, ok = c.u16(); !ok {
		return nil, ErrIncomplete
	}
	if !c.skip(32) { // random
		return nil, ErrIncomplete
	}
	if !c.skipVec8() { // legacy_session_id
		return nil, ErrIncomplete
	}

	// cipher_suites: 2바이트 길이 뒤에 2바이트짜리 항목들.
	ciphers, ok := c.vec16()
	if !ok {
		return nil, ErrIncomplete
	}
	info.CipherSuites = parseU16List(ciphers, true)

	if !c.skipVec8() { // legacy_compression_methods
		return nil, ErrIncomplete
	}

	// 확장 블록은 없을 수도 있습니다(아주 오래된 클라이언트).
	extBlock, ok := c.vec16()
	if !ok {
		return info, nil
	}
	if err := parseExtensions(extBlock, info); err != nil {
		return nil, err
	}
	return info, nil
}

func parseExtensions(b []byte, info *Info) error {
	c := &cursor{b: b}

	for c.remaining() > 0 {
		extType, ok := c.u16()
		if !ok {
			return ErrIncomplete
		}
		body, ok := c.vec16()
		if !ok {
			return ErrIncomplete
		}

		// GREASE 확장은 목록에서 제외합니다. 다만 이후 해석은 건너뜁니다.
		if IsGREASE(extType) {
			continue
		}
		info.Extensions = append(info.Extensions, extType)

		switch extType {
		case extServerName:
			info.HasSNI = true
			info.ServerName = parseSNI(body)
		case extALPN:
			info.ALPN = parseALPN(body)
		case extSupportedVersions:
			info.SupportedVersions = parseSupportedVersions(body)
		case extSignatureAlgorithms:
			// signature_algorithms는 2바이트 길이 뒤 2바이트 항목들이며,
			// JA4는 이 목록만은 정렬하지 않고 원래 순서를 씁니다.
			//
			// GREASE는 여기서도 걸러냅니다. Chrome 152부터 이 목록 맨 앞에
			// 연결마다 다른 GREASE 값(0x7a7a, 0xdada, 0xbaba …)을 넣어서,
			// 남겨두면 같은 Chrome끼리도 JA4_c가 매번 갈립니다. JA4 명세는
			// "GREASE는 어디서 보이든 무시"이고 FoxIO 구현도 이 목록에서 거릅니다.
			// 152 이전에는 이 목록에 GREASE가 없어 드러나지 않았을 뿐입니다.
			c2 := &cursor{b: body}
			if list, ok := c2.vec16(); ok {
				info.SignatureAlgorithms = parseU16List(list, true)
			}
		}
	}
	return nil
}

// parseSNI는 server_name_list에서 첫 host_name을 꺼냅니다.
func parseSNI(b []byte) string {
	c := &cursor{b: b}
	list, ok := c.vec16()
	if !ok {
		return ""
	}

	lc := &cursor{b: list}
	for lc.remaining() > 0 {
		nameType, ok := lc.u8()
		if !ok {
			return ""
		}
		name, ok := lc.vec16()
		if !ok {
			return ""
		}
		if nameType == 0 { // host_name
			return string(name)
		}
	}
	return ""
}

// parseALPN은 프로토콜 이름 목록을 꺼냅니다(각 항목은 1바이트 길이 접두).
func parseALPN(b []byte) []string {
	c := &cursor{b: b}
	list, ok := c.vec16()
	if !ok {
		return nil
	}

	var out []string
	lc := &cursor{b: list}
	for lc.remaining() > 0 {
		p, ok := lc.vec8()
		if !ok {
			break
		}
		out = append(out, string(p))
	}
	return out
}

// parseSupportedVersions는 1바이트 길이 접두 뒤의 2바이트 버전 목록을 꺼냅니다.
func parseSupportedVersions(b []byte) []uint16 {
	c := &cursor{b: b}
	list, ok := c.vec8()
	if !ok {
		return nil
	}
	return parseU16List(list, true)
}

// parseU16List는 바이트열을 2바이트 값 목록으로 자릅니다.
// dropGREASE가 참이면 GREASE 값을 걸러냅니다.
func parseU16List(b []byte, dropGREASE bool) []uint16 {
	out := make([]uint16, 0, len(b)/2)
	for i := 0; i+1 < len(b); i += 2 {
		v := binary.BigEndian.Uint16(b[i : i+2])
		if dropGREASE && IsGREASE(v) {
			continue
		}
		out = append(out, v)
	}
	return out
}

// cursor는 바이트열을 앞에서부터 안전하게 잘라 읽는 도우미입니다.
// 모든 메서드는 남은 바이트가 모자라면 false를 돌려주고 커서를 움직이지 않습니다.
type cursor struct {
	b []byte
	i int
}

func (c *cursor) remaining() int { return len(c.b) - c.i }

func (c *cursor) u8() (byte, bool) {
	if c.remaining() < 1 {
		return 0, false
	}
	v := c.b[c.i]
	c.i++
	return v, true
}

func (c *cursor) u16() (uint16, bool) {
	if c.remaining() < 2 {
		return 0, false
	}
	v := binary.BigEndian.Uint16(c.b[c.i : c.i+2])
	c.i += 2
	return v, true
}

func (c *cursor) skip(n int) bool {
	if c.remaining() < n {
		return false
	}
	c.i += n
	return true
}

// vec8은 1바이트 길이 접두가 붙은 블록을 읽습니다.
func (c *cursor) vec8() ([]byte, bool) {
	n, ok := c.u8()
	if !ok || c.remaining() < int(n) {
		return nil, false
	}
	v := c.b[c.i : c.i+int(n)]
	c.i += int(n)
	return v, true
}

// vec16은 2바이트 길이 접두가 붙은 블록을 읽습니다.
func (c *cursor) vec16() ([]byte, bool) {
	n, ok := c.u16()
	if !ok || c.remaining() < int(n) {
		return nil, false
	}
	v := c.b[c.i : c.i+int(n)]
	c.i += int(n)
	return v, true
}

func (c *cursor) skipVec8() bool {
	_, ok := c.vec8()
	return ok
}
