package h2fp

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"

	"golang.org/x/net/http2"
	"golang.org/x/net/http2/hpack"
)

// frame은 HTTP/2 프레임 하나를 조립합니다.
// 9바이트 헤더: 길이(3) 타입(1) 플래그(1) R+스트림ID(4).
func frame(ftype, flags byte, streamID uint32, payload []byte) []byte {
	b := make([]byte, 0, frameHeaderLen+len(payload))
	n := len(payload)
	b = append(b, byte(n>>16), byte(n>>8), byte(n))
	b = append(b, ftype, flags)
	b = binary.BigEndian.AppendUint32(b, streamID&0x7fff_ffff)
	return append(b, payload...)
}

// settingsPayload는 (id, value) 쌍들을 SETTINGS 페이로드로 만듭니다.
func settingsPayload(pairs ...[2]uint32) []byte {
	b := make([]byte, 0, len(pairs)*6)
	for _, p := range pairs {
		b = binary.BigEndian.AppendUint16(b, uint16(p[0]))
		b = binary.BigEndian.AppendUint32(b, p[1])
	}
	return b
}

// hpackBlock은 주어진 순서 그대로 헤더를 HPACK으로 인코딩합니다.
func hpackBlock(fields ...[2]string) []byte {
	var buf bytes.Buffer
	enc := hpack.NewEncoder(&buf)
	for _, f := range fields {
		_ = enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]})
	}
	return buf.Bytes()
}

// chromeLike는 Chrome이 보내는 것과 같은 모양의 개시 시퀀스를 만듭니다.
func chromeLike() []byte {
	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, 0, 0, settingsPayload(
		[2]uint32{0x1, 65536},   // HEADER_TABLE_SIZE
		[2]uint32{0x2, 0},       // ENABLE_PUSH
		[2]uint32{0x4, 6291456}, // INITIAL_WINDOW_SIZE
		[2]uint32{0x6, 262144},  // MAX_HEADER_LIST_SIZE
	))...)
	b = append(b, frame(frameWindowUpdate, 0, 0,
		binary.BigEndian.AppendUint32(nil, 15663105))...)
	b = append(b, frame(frameHeaders, flagEndHeaders|0x1, 1, hpackBlock(
		[2]string{":method", "GET"},
		[2]string{":authority", "example.test"},
		[2]string{":scheme", "https"},
		[2]string{":path", "/"},
		[2]string{"user-agent", "Chrome/151"},
		[2]string{"accept", "text/html"},
	))...)
	return b
}

func TestParseChromeLikeSequence(t *testing.T) {
	fp, err := Parse(chromeLike())
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	const want = "1:65536,2:0,4:6291456,6:262144|15663105|0|m,a,s,p"
	if fp.Akamai != want {
		t.Errorf("Akamai =\n  %s\nwant\n  %s", fp.Akamai, want)
	}

	if len(fp.Settings) != 4 {
		t.Fatalf("SETTINGS %d개, want 4", len(fp.Settings))
	}
	if fp.Settings[0].Name != "HEADER_TABLE_SIZE" || fp.Settings[0].Value != 65536 {
		t.Errorf("첫 SETTINGS = %+v", fp.Settings[0])
	}
	if fp.WindowUpdate != 15663105 {
		t.Errorf("WindowUpdate = %d, want 15663105", fp.WindowUpdate)
	}

	wantPseudo := []string{":method", ":authority", ":scheme", ":path"}
	if strings.Join(fp.PseudoHeaderOrder, ",") != strings.Join(wantPseudo, ",") {
		t.Errorf("의사헤더 순서 = %v, want %v", fp.PseudoHeaderOrder, wantPseudo)
	}
	wantHeaders := []string{"user-agent", "accept"}
	if strings.Join(fp.HeaderOrder, ",") != strings.Join(wantHeaders, ",") {
		t.Errorf("헤더 순서 = %v, want %v", fp.HeaderOrder, wantHeaders)
	}
}

// TestPseudoHeaderOrderMatters는 같은 의사헤더라도 순서가 다르면 지문이
// 달라지는지 확인합니다. Chrome은 m,a,s,p / Firefox는 m,p,a,s 입니다.
func TestPseudoHeaderOrderMatters(t *testing.T) {
	firefoxLike := func() []byte {
		var b []byte
		b = append(b, Preface...)
		b = append(b, frame(frameSettings, 0, 0, settingsPayload(
			[2]uint32{0x1, 65536},
			[2]uint32{0x2, 0},
			[2]uint32{0x4, 131072},
			[2]uint32{0x5, 16384},
		))...)
		b = append(b, frame(frameHeaders, flagEndHeaders, 1, hpackBlock(
			[2]string{":method", "GET"},
			[2]string{":path", "/"},
			[2]string{":authority", "example.test"},
			[2]string{":scheme", "https"},
		))...)
		return b
	}

	chrome, err := Parse(chromeLike())
	if err != nil {
		t.Fatalf("chrome Parse: %v", err)
	}
	firefox, err := Parse(firefoxLike())
	if err != nil {
		t.Fatalf("firefox Parse: %v", err)
	}

	if got := lastSection(chrome.Akamai); got != "m,a,s,p" {
		t.Errorf("chrome 의사헤더 = %q, want m,a,s,p", got)
	}
	if got := lastSection(firefox.Akamai); got != "m,p,a,s" {
		t.Errorf("firefox 의사헤더 = %q, want m,p,a,s", got)
	}
	if chrome.Akamai == firefox.Akamai {
		t.Error("서로 다른 브라우저인데 지문이 같음")
	}
}

func TestParseRequiresPreface(t *testing.T) {
	b := []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n" + strings.Repeat("x", 40))
	if _, err := Parse(b); !errors.Is(err, ErrNoPreface) {
		t.Errorf("err = %v, want ErrNoPreface", err)
	}
}

func TestParseIncomplete(t *testing.T) {
	full := chromeLike()

	// preface조차 다 안 온 경우.
	if _, err := Parse(full[:10]); !errors.Is(err, ErrIncomplete) {
		t.Errorf("preface 미완: err = %v, want ErrIncomplete", err)
	}
	// SETTINGS까지만 오고 HEADERS가 아직 안 온 경우.
	if _, err := Parse(full[:len(Preface)+10]); !errors.Is(err, ErrIncomplete) {
		t.Errorf("HEADERS 미도착: err = %v, want ErrIncomplete", err)
	}
}

// TestParseIgnoresSettingsAck는 빈 SETTINGS ACK 프레임이 실제 설정을
// 덮어쓰지 않는지 확인합니다. ACK를 잘못 받아들이면 지문이 빈 값이 됩니다.
func TestParseIgnoresSettingsAck(t *testing.T) {
	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, flagAck, 0, nil)...) // ACK가 먼저 옴
	b = append(b, frame(frameSettings, 0, 0, settingsPayload(
		[2]uint32{0x1, 4096},
	))...)
	b = append(b, frame(frameHeaders, flagEndHeaders, 1, hpackBlock(
		[2]string{":method", "GET"},
	))...)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(fp.Settings) != 1 || fp.Settings[0].Value != 4096 {
		t.Errorf("SETTINGS = %+v, ACK가 실제 설정을 덮어썼을 수 있음", fp.Settings)
	}
}

// TestParsePaddedHeaders는 PADDED 플래그가 붙은 HEADERS를 올바르게
// 잘라내는지 확인합니다. 패딩을 안 걷어내면 HPACK 디코드가 깨집니다.
func TestParsePaddedHeaders(t *testing.T) {
	block := hpackBlock(
		[2]string{":method", "GET"},
		[2]string{":path", "/"},
	)
	const padLen = 7
	payload := append([]byte{padLen}, block...)
	payload = append(payload, make([]byte, padLen)...)

	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, 0, 0, settingsPayload([2]uint32{0x1, 4096}))...)
	b = append(b, frame(frameHeaders, flagEndHeaders|flagPadded, 1, payload)...)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{":method", ":path"}
	if strings.Join(fp.PseudoHeaderOrder, ",") != strings.Join(want, ",") {
		t.Errorf("의사헤더 = %v, want %v", fp.PseudoHeaderOrder, want)
	}
}

// TestParseContinuation은 헤더 블록이 CONTINUATION 프레임으로 이어질 때
// 조각을 이어붙이는지 확인합니다.
func TestParseContinuation(t *testing.T) {
	block := hpackBlock(
		[2]string{":method", "GET"},
		[2]string{":authority", "example.test"},
		[2]string{":scheme", "https"},
		[2]string{":path", "/"},
	)
	split := len(block) / 2

	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, 0, 0, settingsPayload([2]uint32{0x1, 4096}))...)
	// 첫 조각에는 END_HEADERS를 붙이지 않습니다.
	b = append(b, frame(frameHeaders, 0, 1, block[:split])...)
	b = append(b, frame(frameContinuation, flagEndHeaders, 1, block[split:])...)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	want := []string{":method", ":authority", ":scheme", ":path"}
	if strings.Join(fp.PseudoHeaderOrder, ",") != strings.Join(want, ",") {
		t.Errorf("의사헤더 = %v, want %v", fp.PseudoHeaderOrder, want)
	}
}

func TestParsePriorityFrames(t *testing.T) {
	// PRIORITY 페이로드: E(1비트)+의존 스트림(31비트), 가중치(1바이트).
	pri := binary.BigEndian.AppendUint32(nil, 0x8000_0000|3) // exclusive, depends on 3
	pri = append(pri, 220)

	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, 0, 0, settingsPayload([2]uint32{0x1, 4096}))...)
	b = append(b, frame(framePriority, 0, 5, pri)...)
	b = append(b, frame(frameHeaders, flagEndHeaders, 1, hpackBlock(
		[2]string{":method", "GET"},
	))...)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(fp.Priorities) != 1 {
		t.Fatalf("PRIORITY %d개, want 1", len(fp.Priorities))
	}
	p := fp.Priorities[0]
	if p.StreamID != 5 || !p.Exclusive || p.DependsOn != 3 || p.Weight != 220 {
		t.Errorf("PRIORITY = %+v", p)
	}
	if !strings.Contains(fp.Akamai, "|5:1:3:220|") {
		t.Errorf("Akamai에 PRIORITY 구획이 없음: %s", fp.Akamai)
	}
}

func TestUnknownSettingIsNamed(t *testing.T) {
	var b []byte
	b = append(b, Preface...)
	b = append(b, frame(frameSettings, 0, 0, settingsPayload([2]uint32{0xabcd, 1}))...)
	b = append(b, frame(frameHeaders, flagEndHeaders, 1, hpackBlock(
		[2]string{":method", "GET"},
	))...)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if len(fp.Settings) != 1 || !strings.HasPrefix(fp.Settings[0].Name, "UNKNOWN_") {
		t.Errorf("알 수 없는 설정에 이름이 없음: %+v", fp.Settings)
	}
	// 축약 지문에는 이름이 아니라 숫자 ID가 들어가야 합니다.
	if !strings.HasPrefix(fp.Akamai, "43981:1|") {
		t.Errorf("Akamai = %s, 숫자 ID로 시작해야 함", fp.Akamai)
	}
}

// lastSection은 Akamai 지문의 마지막 구획(의사헤더 순서)을 꺼냅니다.
func lastSection(s string) string {
	parts := strings.Split(s, "|")
	return parts[len(parts)-1]
}

// --- 연결 하나에 요청 여럿 ---

// twoRequestStream은 요청 두 개가 실린 연결 바이트열을 만듭니다.
//
// 두 번째 요청은 HPACK 동적 테이블에 있는 항목을 참조합니다. 첫 블록을
// 건너뛰고 두 번째만 풀면 깨지는 상황을 일부러 만듭니다.
func twoRequestStream(t *testing.T) []byte {
	t.Helper()

	var out bytes.Buffer
	out.WriteString(Preface)

	fr := http2.NewFramer(&out, nil)
	if err := fr.WriteSettings(
		http2.Setting{ID: http2.SettingHeaderTableSize, Val: 65536},
		http2.Setting{ID: http2.SettingEnablePush, Val: 0},
	); err != nil {
		t.Fatal(err)
	}
	if err := fr.WriteWindowUpdate(0, 15663105); err != nil {
		t.Fatal(err)
	}

	// 인코더 하나로 두 블록을 씁니다. 연결 하나면 테이블이 이어집니다.
	var hbuf bytes.Buffer
	enc := hpack.NewEncoder(&hbuf)

	write := func(streamID uint32, fields [][2]string) {
		hbuf.Reset()
		for _, f := range fields {
			if err := enc.WriteField(hpack.HeaderField{Name: f[0], Value: f[1]}); err != nil {
				t.Fatal(err)
			}
		}
		err := fr.WriteHeaders(http2.HeadersFrameParam{
			StreamID:      streamID,
			BlockFragment: append([]byte(nil), hbuf.Bytes()...),
			EndStream:     true,
			EndHeaders:    true,
		})
		if err != nil {
			t.Fatal(err)
		}
	}

	write(1, [][2]string{
		{":method", "GET"}, {":authority", "example.com"},
		{":scheme", "https"}, {":path", "/first"},
		{"user-agent", "테스트"}, {"accept", "text/html"},
	})
	write(3, [][2]string{
		{":method", "GET"}, {":authority", "example.com"},
		{":scheme", "https"}, {":path", "/second"},
		{"user-agent", "테스트"}, {"accept", "text/html"},
		{"referer", "https://example.com/first"}, {"cookie", "sid=abc"},
	})
	return out.Bytes()
}

// TestParseRequestSelectsByPath는 두 번째 요청의 헤더 순서를 짚어내는지
// 봅니다.
//
// 첫 프레임만 보면 두 번째 요청부터 첫 요청의 순서가 다시 나옵니다.
// 쿠키나 리퍼러가 붙은 요청의 순서를 영영 못 보게 됩니다.
func TestParseRequestSelectsByPath(t *testing.T) {
	b := twoRequestStream(t)

	first, err := ParseRequest(b, "/first")
	if err != nil {
		t.Fatalf("/first: %v", err)
	}
	if got := strings.Join(first.HeaderOrder, ","); got != "user-agent,accept" {
		t.Errorf("/first 순서 = %q", got)
	}

	second, err := ParseRequest(b, "/second")
	if err != nil {
		t.Fatalf("/second: %v", err)
	}
	want := "user-agent,accept,referer,cookie"
	if got := strings.Join(second.HeaderOrder, ","); got != want {
		t.Errorf("/second 순서 = %q, want %q", got, want)
	}

	// 연결 수준 정보는 어느 요청을 고르든 같아야 합니다.
	if first.Akamai != second.Akamai {
		t.Errorf("Akamai가 요청마다 다름:\n  %s\n  %s", first.Akamai, second.Akamai)
	}
}

// TestParseKeepsFirstRequestBehaviour는 기존 Parse가 그대로인지 봅니다.
func TestParseKeepsFirstRequestBehaviour(t *testing.T) {
	b := twoRequestStream(t)

	fp, err := Parse(b)
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}
	if got := strings.Join(fp.HeaderOrder, ","); got != "user-agent,accept" {
		t.Errorf("Parse는 첫 요청을 줘야 함: %q", got)
	}
}

// TestParseRequestFailsOnUnknownPath는 못 찾았을 때 첫 요청으로 물러서지
// 않는지 봅니다. 엉뚱한 요청의 순서를 맞다고 내놓는 편이 더 나쁩니다.
func TestParseRequestFailsOnUnknownPath(t *testing.T) {
	b := twoRequestStream(t)

	if _, err := ParseRequest(b, "/없는경로"); err == nil {
		t.Error("없는 경로인데 오류가 없음 — 조용히 첫 요청을 준 것으로 보입니다")
	}
}
