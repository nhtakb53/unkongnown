// Package h1fp는 HTTP/1.1 요청의 1층 지문을 뽑습니다.
//
// # 왜 따로 필요한가
//
// h2에서는 헤더가 HPACK으로 압축되어 오므로 프레임을 풀어야 순서를 봅니다
// (h2fp). h1은 평문이라 훨씬 단순하지만, 대신 h2에는 없는 것이 하나 있습니다.
//
// **대소문자입니다.** HTTP/1.1의 헤더 이름은 대소문자를 구분하지 않지만,
// 실제로 어떻게 써서 보내는지는 클라이언트마다 다릅니다. Chrome은
// "User-Agent"로 보내고 어떤 라이브러리는 "user-agent"로 보냅니다.
// h2는 소문자로 강제되므로 이 축이 아예 없습니다.
//
// 그래서 h1 지문은 (순서, 대소문자) 두 가지입니다.
package h1fp

import (
	"errors"
	"fmt"
	"strings"
)

// ErrIncomplete는 요청이 아직 다 도착하지 않았을 때입니다.
var ErrIncomplete = errors.New("h1fp: 요청 헤더가 아직 다 오지 않음")

// Fingerprint는 h1 요청 하나에서 관찰한 것입니다.
type Fingerprint struct {
	// Method와 Path, Version은 요청 줄입니다.
	Method  string `json:"method"`
	Path    string `json:"path"`
	Version string `json:"version"`

	// HeaderOrder는 보낸 순서 그대로의 헤더 이름입니다.
	// 대소문자도 보낸 그대로 둡니다 — 그 자체가 지문입니다.
	HeaderOrder []string `json:"header_order"`

	// Fingerprint는 순서와 대소문자를 한 줄로 요약한 것입니다.
	Fingerprint string `json:"fingerprint"`
}

// Parse는 복호화된 h1 요청 바이트에서 지문을 뽑습니다.
//
// b는 TLS 종단 이후의 평문이어야 하며 요청 맨 앞부터 시작해야 합니다.
// 헤더 끝(빈 줄)까지 오지 않았으면 ErrIncomplete입니다.
func Parse(b []byte) (*Fingerprint, error) {
	s := string(b)

	// 헤더는 빈 줄로 끝납니다. 관대하게 \n\n도 받습니다 — 우리가 재려는
	// 것은 형식 준수가 아니라 순서입니다.
	end := strings.Index(s, "\r\n\r\n")
	sep := "\r\n"
	if end < 0 {
		if end = strings.Index(s, "\n\n"); end < 0 {
			return nil, ErrIncomplete
		}
		sep = "\n"
	}

	lines := strings.Split(s[:end], sep)
	if len(lines) == 0 || lines[0] == "" {
		return nil, ErrIncomplete
	}

	fp := &Fingerprint{}
	parts := strings.Fields(lines[0])
	if len(parts) < 3 {
		return nil, fmt.Errorf("h1fp: 요청 줄이 이상함: %q", lines[0])
	}
	fp.Method, fp.Path, fp.Version = parts[0], parts[1], parts[2]

	for _, line := range lines[1:] {
		// 이어지는 줄(공백으로 시작)은 앞 헤더의 연장입니다.
		// 새 헤더가 아니므로 순서에 넣지 않습니다.
		if line == "" || line[0] == ' ' || line[0] == '\t' {
			continue
		}
		colon := strings.IndexByte(line, ':')
		if colon <= 0 {
			continue
		}
		fp.HeaderOrder = append(fp.HeaderOrder, line[:colon])
	}

	fp.Fingerprint = fp.summarize()
	return fp, nil
}

// summarize는 순서와 대소문자를 한 줄로 만듭니다.
//
//	GET|HTTP/1.1|Host,Connection,User-Agent,Accept
func (fp *Fingerprint) summarize() string {
	return fp.Method + "|" + fp.Version + "|" + strings.Join(fp.HeaderOrder, ",")
}

// LowerOrder는 대소문자를 무시한 순서입니다.
// 순서만 비교하고 싶을 때 씁니다.
func (fp *Fingerprint) LowerOrder() []string {
	out := make([]string, len(fp.HeaderOrder))
	for i, h := range fp.HeaderOrder {
		out[i] = strings.ToLower(h)
	}
	return out
}

// CasingOf는 헤더 이름들이 어떤 대소문자 관례를 따르는지 말합니다.
//
// 라이브러리마다 다릅니다. Go의 net/http는 정규화해서 "User-Agent"로
// 보내고, 어떤 것은 소문자로 보냅니다. 섞여 있으면 그것도 신호입니다.
func (fp *Fingerprint) CasingOf() string {
	var lower, canonical, other int
	for _, h := range fp.HeaderOrder {
		switch {
		case h == strings.ToLower(h):
			lower++
		case h == canonicalize(h):
			canonical++
		default:
			other++
		}
	}
	switch {
	case other > 0:
		return "제각각"
	case lower > 0 && canonical > 0:
		return "섞임"
	case lower > 0:
		return "소문자"
	case canonical > 0:
		return "표준형"
	default:
		return "(없음)"
	}
}

// canonicalize는 "user-agent"를 "User-Agent"로 만듭니다.
func canonicalize(h string) string {
	parts := strings.Split(h, "-")
	for i, p := range parts {
		if p == "" {
			continue
		}
		parts[i] = strings.ToUpper(p[:1]) + strings.ToLower(p[1:])
	}
	return strings.Join(parts, "-")
}
