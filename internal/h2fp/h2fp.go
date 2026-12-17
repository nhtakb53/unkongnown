// Package h2fp는 HTTP/2 연결 개시 시퀀스에서 클라이언트 지문을 뽑아냅니다.
//
// HTTP/2 클라이언트는 첫 요청을 보내기 전에 자기 설정을 통보합니다. 그 값과
// 순서, 그리고 의사헤더의 전송 순서가 구현마다 고정되어 있어서 지문이 됩니다.
// TLS의 JA4가 0층의 첫 관문이라면, 이쪽은 두 번째 관문입니다.
//
//	클라이언트 → 서버
//	  "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"   매직 preface (24바이트 고정)
//	  SETTINGS 프레임                       파라미터 값과 순서
//	  WINDOW_UPDATE 프레임                  증분값
//	  PRIORITY 프레임들                     있을 수도 없을 수도
//	  HEADERS 프레임                        의사헤더 순서 (HPACK 압축됨)
//
// 의사헤더 순서는 브라우저별로 다릅니다. Chrome은 m,a,s,p / Firefox는 m,p,a,s /
// Safari는 m,s,p,a 입니다.
package h2fp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/net/http2/hpack"
)

// Preface는 모든 HTTP/2 클라이언트가 연결 시작에 보내는 고정 바이트열입니다.
const Preface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"

var (
	// ErrNoPreface는 바이트가 HTTP/2 연결로 시작하지 않는다는 뜻입니다.
	ErrNoPreface = errors.New("h2fp: HTTP/2 preface가 없음")
	// ErrIncomplete는 아직 지문을 뽑을 만큼 바이트가 모이지 않았다는 뜻입니다.
	ErrIncomplete = errors.New("h2fp: 데이터가 아직 부족함")
)

// 프레임 타입 (RFC 9113 §6).
const (
	frameData         byte = 0x0
	frameHeaders      byte = 0x1
	framePriority     byte = 0x2
	frameSettings     byte = 0x4
	frameWindowUpdate byte = 0x8
	frameContinuation byte = 0x9
)

// HEADERS/SETTINGS 프레임 플래그.
const (
	flagAck        byte = 0x1 // SETTINGS
	flagEndHeaders byte = 0x4 // HEADERS, CONTINUATION
	flagPadded     byte = 0x8 // HEADERS
	flagPriority   byte = 0x20
)

const frameHeaderLen = 9

// Setting은 SETTINGS 프레임의 파라미터 하나입니다.
type Setting struct {
	ID    uint16 `json:"id"`
	Name  string `json:"name"`
	Value uint32 `json:"value"`
}

// Priority는 PRIORITY 프레임 하나입니다.
type Priority struct {
	StreamID  uint32 `json:"stream_id"`
	Exclusive bool   `json:"exclusive"`
	DependsOn uint32 `json:"depends_on"`
	Weight    uint8  `json:"weight"`
}

// Fingerprint는 HTTP/2 연결 개시에서 관찰한 지문입니다.
type Fingerprint struct {
	// Settings는 SETTINGS 프레임의 파라미터를 전송 순서 그대로 담습니다.
	// 값뿐 아니라 순서와 개수도 지문의 일부입니다.
	Settings []Setting `json:"settings"`

	// WindowUpdate는 연결 수준 WINDOW_UPDATE의 증분값입니다. 없으면 0.
	WindowUpdate uint32 `json:"window_update"`

	Priorities []Priority `json:"priorities,omitempty"`

	// PseudoHeaderOrder는 :method, :authority 같은 의사헤더의 전송 순서입니다.
	PseudoHeaderOrder []string `json:"pseudo_header_order"`

	// HeaderOrder는 일반 헤더의 전송 순서입니다.
	//
	// Go의 http.Header는 map이라 순서를 잃어버리므로, 1층 지문의 순서 정보는
	// 여기서만 얻을 수 있습니다.
	HeaderOrder []string `json:"header_order"`

	// Akamai는 업계에서 통용되는 축약 지문 문자열입니다.
	Akamai string `json:"akamai"`
}

// settingNames는 RFC 9113 및 확장 명세의 SETTINGS 식별자입니다.
var settingNames = map[uint16]string{
	0x1: "HEADER_TABLE_SIZE",
	0x2: "ENABLE_PUSH",
	0x3: "MAX_CONCURRENT_STREAMS",
	0x4: "INITIAL_WINDOW_SIZE",
	0x5: "MAX_FRAME_SIZE",
	0x6: "MAX_HEADER_LIST_SIZE",
	0x8: "ENABLE_CONNECT_PROTOCOL", // RFC 8441
	0x9: "NO_RFC7540_PRIORITIES",   // RFC 9218
}

// Parse는 연결의 *첫* 요청에서 지문을 뽑습니다.
//
// b는 TLS 종단 이후의 평문 바이트여야 하며, 연결의 맨 앞부터 시작해야 합니다.
// 첫 HEADERS 프레임까지 도착하지 않았으면 ErrIncomplete를 돌려줍니다.
func Parse(b []byte) (*Fingerprint, error) { return ParseRequest(b, "") }

// ParseRequest는 지정한 경로의 요청에서 지문을 뽑습니다.
//
// # 왜 경로로 고르는가
//
// 브라우저는 연결 하나로 여러 요청을 보냅니다. 첫 HEADERS 프레임만 보면
// 두 번째 요청부터는 첫 요청의 순서가 다시 나옵니다 — 쿠키나 리퍼러가
// 붙은 요청의 순서를 영영 못 보게 됩니다. 실제로 이것 때문에 시험이
// 연결 재사용 여부에 따라 들쭉날쭉했습니다.
//
// 스트림 번호로 고르는 편이 정석이지만, 핸들러는 자기 스트림 번호를
// 모릅니다. 경로는 알고 있으므로 그것으로 맞춥니다.
//
// wantPath가 비어 있으면 첫 요청을 씁니다.
//
// # HPACK은 이어집니다
//
// 동적 테이블이 연결 내내 누적되므로, 세 번째 블록만 따로 풀 수 없습니다.
// 앞의 블록들을 같은 디코더로 순서대로 먹여야 합니다. 그래서 블록을
// 모아 두었다가 한 디코더로 차례로 풉니다.
func ParseRequest(b []byte, wantPath string) (*Fingerprint, error) {
	if len(b) < len(Preface) {
		return nil, ErrIncomplete
	}
	if string(b[:len(Preface)]) != Preface {
		return nil, ErrNoPreface
	}
	b = b[len(Preface):]

	fp := &Fingerprint{}
	var blocks [][]byte // 완성된 HPACK 블록들을 도착 순서대로
	var pending []byte

	for len(b) >= frameHeaderLen {
		length := int(b[0])<<16 | int(b[1])<<8 | int(b[2])
		ftype := b[3]
		flags := b[4]
		streamID := binary.BigEndian.Uint32(b[5:9]) & 0x7fff_ffff

		if len(b) < frameHeaderLen+length {
			break // 프레임이 아직 다 안 왔습니다.
		}
		payload := b[frameHeaderLen : frameHeaderLen+length]
		b = b[frameHeaderLen+length:]

		switch ftype {
		case frameSettings:
			// ACK는 빈 프레임이므로 건너뜁니다. 지문은 클라이언트가 처음
			// 보내는 실제 설정에만 있습니다.
			if flags&flagAck == 0 && fp.Settings == nil {
				fp.Settings = parseSettings(payload)
			}

		case frameWindowUpdate:
			// 연결 수준(스트림 0)의 증분만 지문에 씁니다.
			if streamID == 0 && len(payload) == 4 && fp.WindowUpdate == 0 {
				fp.WindowUpdate = binary.BigEndian.Uint32(payload) & 0x7fff_ffff
			}

		case framePriority:
			if p, ok := parsePriority(streamID, payload); ok {
				fp.Priorities = append(fp.Priorities, p)
			}

		case frameHeaders:
			frag, ok := headerFragment(flags, payload)
			if !ok {
				return nil, fmt.Errorf("h2fp: HEADERS 프레임이 손상됨")
			}
			pending = append(pending, frag...)
			if flags&flagEndHeaders != 0 {
				blocks = append(blocks, pending)
				pending = nil
			}

		case frameContinuation:
			pending = append(pending, payload...)
			if flags&flagEndHeaders != 0 {
				blocks = append(blocks, pending)
				pending = nil
			}

		case frameData:
			// 본문은 지문과 무관합니다. 다음 요청이 뒤에 올 수 있으므로
			// 여기서 멈추지 않습니다.
		}
	}

	if len(blocks) == 0 {
		return nil, ErrIncomplete
	}
	if err := fp.decodeBlocks(blocks, wantPath); err != nil {
		return nil, err
	}

	fp.Akamai = fp.akamaiString()
	return fp, nil
}

func parseSettings(payload []byte) []Setting {
	out := make([]Setting, 0, len(payload)/6)
	for i := 0; i+6 <= len(payload); i += 6 {
		id := binary.BigEndian.Uint16(payload[i : i+2])
		name, ok := settingNames[id]
		if !ok {
			name = fmt.Sprintf("UNKNOWN_%#x", id)
		}
		out = append(out, Setting{
			ID:    id,
			Name:  name,
			Value: binary.BigEndian.Uint32(payload[i+2 : i+6]),
		})
	}
	return out
}

func parsePriority(streamID uint32, payload []byte) (Priority, bool) {
	if len(payload) != 5 {
		return Priority{}, false
	}
	dep := binary.BigEndian.Uint32(payload[0:4])
	return Priority{
		StreamID:  streamID,
		Exclusive: dep&0x8000_0000 != 0,
		DependsOn: dep & 0x7fff_ffff,
		Weight:    payload[4],
	}, true
}

// headerFragment는 HEADERS 프레임 페이로드에서 HPACK 블록만 잘라냅니다.
// 앞쪽 패딩 길이와 우선순위 필드, 뒤쪽 패딩을 걷어내야 합니다.
func headerFragment(flags byte, payload []byte) ([]byte, bool) {
	var padLen int
	if flags&flagPadded != 0 {
		if len(payload) < 1 {
			return nil, false
		}
		padLen = int(payload[0])
		payload = payload[1:]
	}
	if flags&flagPriority != 0 {
		if len(payload) < 5 {
			return nil, false
		}
		payload = payload[5:]
	}
	if padLen > len(payload) {
		return nil, false
	}
	return payload[:len(payload)-padLen], true
}

// decodeBlocks는 HPACK 블록들을 한 디코더로 차례로 풀고, 원하는 요청의
// 헤더 순서를 골라 담습니다.
//
// 디코더를 블록마다 새로 만들면 안 됩니다. 동적 테이블이 연결 내내
// 누적되므로 앞을 건너뛰면 뒤가 깨집니다.
func (fp *Fingerprint) decodeBlocks(blocks [][]byte, wantPath string) error {
	var cur request
	dec := hpack.NewDecoder(4096, func(f hpack.HeaderField) {
		if strings.HasPrefix(f.Name, ":") {
			cur.pseudo = append(cur.pseudo, f.Name)
			if f.Name == ":path" {
				cur.path = f.Value
			}
			return
		}
		cur.headers = append(cur.headers, f.Name)
	})

	var chosen *request
	for _, block := range blocks {
		cur = request{}
		if _, err := dec.Write(block); err != nil {
			return fmt.Errorf("h2fp: HPACK 디코드: %w", err)
		}
		got := cur

		if chosen == nil && (wantPath == "" || got.path == wantPath) {
			c := got
			chosen = &c
			if wantPath == "" {
				break
			}
		}
	}
	if err := dec.Close(); err != nil {
		return fmt.Errorf("h2fp: HPACK 종료: %w", err)
	}

	if chosen == nil {
		// 찾는 경로가 이 연결에 없습니다. 첫 요청으로 물러서지 않습니다 —
		// 엉뚱한 요청의 순서를 맞다고 내놓는 편이 더 나쁩니다.
		return fmt.Errorf("h2fp: %q 요청을 찾지 못했습니다 (블록 %d개)",
			wantPath, len(blocks))
	}
	fp.PseudoHeaderOrder = chosen.pseudo
	fp.HeaderOrder = chosen.headers
	return nil
}

// request는 HEADERS 블록 하나에서 읽어낸 것입니다.
type request struct {
	path    string
	pseudo  []string
	headers []string
}

// akamaiString은 업계에서 통용되는 축약 지문을 만듭니다.
//
//	SETTINGS | WINDOW_UPDATE | PRIORITY | 의사헤더순서
//	1:65536,2:0,4:6291456,6:262144|15663105|0|m,a,s,p
//
// 각 구획은 값이 없으면 "0"입니다.
func (fp *Fingerprint) akamaiString() string {
	settings := make([]string, len(fp.Settings))
	for i, s := range fp.Settings {
		settings[i] = strconv.FormatUint(uint64(s.ID), 10) + ":" +
			strconv.FormatUint(uint64(s.Value), 10)
	}

	window := "0"
	if fp.WindowUpdate != 0 {
		window = strconv.FormatUint(uint64(fp.WindowUpdate), 10)
	}

	priority := "0"
	if len(fp.Priorities) > 0 {
		parts := make([]string, len(fp.Priorities))
		for i, p := range fp.Priorities {
			excl := 0
			if p.Exclusive {
				excl = 1
			}
			parts[i] = fmt.Sprintf("%d:%d:%d:%d", p.StreamID, excl, p.DependsOn, p.Weight)
		}
		priority = strings.Join(parts, ",")
	}

	// 의사헤더는 이름의 첫 글자로 축약합니다: :method → m 등.
	letters := make([]string, 0, len(fp.PseudoHeaderOrder))
	for _, name := range fp.PseudoHeaderOrder {
		if len(name) > 1 {
			letters = append(letters, name[1:2])
		}
	}
	pseudo := "0"
	if len(letters) > 0 {
		pseudo = strings.Join(letters, ",")
	}

	return strings.Join(settings, ",") + "|" + window + "|" + priority + "|" + pseudo
}
