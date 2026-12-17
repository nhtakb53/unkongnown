// Package jsprobe는 브라우저 안에서 실행되는 계측 페이지와 그 결과 모델입니다.
//
// 0층·1층 계측이 브라우저가 흘린 바이트를 수동적으로 주웠다면, 여기서부터는
// 브라우저에 코드를 보내 실행시키고 결과를 회수합니다. 2층(자동화 흔적),
// 3층(CDP 프로토콜 지문), 4층(하드웨어·환경)이 여기서 측정됩니다.
//
// 결과는 점 표기 키의 평면 맵입니다. 구조체로 엄격히 정의하지 않은 이유는
// 프로브를 추가할 때 Go 쪽을 건드리지 않아도 되고, 키 단위 diff가 그대로
// 할 일 목록이 되기 때문입니다.
package jsprobe

import (
	"crypto/rand"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

//go:embed probe.html
var pageHTML string

//go:embed behavior.html
var behaviorHTML string

// configPlaceholder는 페이지에서 서버 설정이 주입될 자리입니다.
const configPlaceholder = "__WK_CONFIG__"

// Result는 브라우저가 돌려보낸 측정 결과입니다.
type Result struct {
	// Probes는 프로브 이름 → 값입니다. 값은 JSON 스칼라 또는 배열입니다.
	Probes map[string]any `json:"probes"`

	// Errors는 실행에 실패한 프로브입니다. 브라우저마다 없는 API가 있으므로
	// 일부 실패는 정상이며, 무엇이 실패했는지 자체도 지문의 일부입니다.
	Errors map[string]string `json:"errors,omitempty"`
}

// Keys는 프로브 이름을 정렬해 돌려줍니다.
func (r *Result) Keys() []string {
	if r == nil {
		return nil
	}
	out := make([]string, 0, len(r.Probes))
	for k := range r.Probes {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// Value는 프로브 값을 비교 가능한 문자열로 만듭니다.
//
// JSON으로 직렬화하는 이유는 배열과 스칼라를 한 방식으로 다루기 위해서이고,
// 왕복(저장 후 로드) 후에도 같은 문자열이 나오게 하기 위해서입니다.
func (r *Result) Value(key string) string {
	if r == nil {
		return ""
	}
	v, ok := r.Probes[key]
	if !ok {
		return ""
	}
	return Canonical(v)
}

// Canonical은 값을 안정적인 문자열 표현으로 바꿉니다.
func Canonical(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case bool:
		if t {
			return "true"
		}
		return "false"
	case float64:
		// JSON 숫자는 전부 float64로 들어옵니다. 정수는 정수로 보여줍니다.
		if t == float64(int64(t)) {
			return fmt.Sprintf("%d", int64(t))
		}
		return fmt.Sprintf("%g", t)
	case []any:
		if len(t) == 0 {
			return "[]"
		}
		parts := make([]string, len(t))
		for i, e := range t {
			parts[i] = Canonical(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return fmt.Sprint(v)
		}
		return string(b)
	}
}

// NewToken은 페이지 로드와 결과 전송을 짝지을 임의 토큰을 만듭니다.
func NewToken() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("jsprobe: 토큰 생성: %w", err)
	}
	return hex.EncodeToString(b), nil
}

// Options는 계측 페이지의 동작을 정합니다.
type Options struct {
	// WebRTC가 참이면 ICE 후보를 모아 어떤 종류의 주소가 드러나는지
	// 확인합니다. 외부 STUN 서버를 부르므로 기본값이 아닙니다.
	WebRTC bool
}

// Page는 주어진 토큰이 박힌 정적 지문 계측 페이지를 돌려줍니다.
// 2~4층의 환경 값을 한 번에 수집합니다.
func Page(token string) (string, error) {
	return PageWith(token, Options{})
}

// PageWith는 설정을 적용한 계측 페이지를 돌려줍니다.
func PageWith(token string, opts Options) (string, error) {
	return injectWith(pageHTML, token, opts)
}

// BehaviorPage는 행동 계측 페이지를 돌려줍니다.
//
// 정적 페이지와 목적이 다릅니다. 이쪽은 로드만으로는 아무것도 알 수 없고,
// 사람이든 엔진이든 실제로 조작을 해야 값이 나옵니다. 마우스 궤적과 키
// 타이밍은 "무엇을 보고하는가"가 아니라 "어떻게 움직이는가"의 문제입니다.
func BehaviorPage(token string) (string, error) {
	return inject(behaviorHTML, token)
}

func inject(page, token string) (string, error) {
	return injectWith(page, token, Options{})
}

func injectWith(page, token string, opts Options) (string, error) {
	cfg, err := json.Marshal(struct {
		Token  string `json:"token"`
		WebRTC bool   `json:"webrtc"`
	}{Token: token, WebRTC: opts.WebRTC})
	if err != nil {
		return "", fmt.Errorf("jsprobe: 설정 직렬화: %w", err)
	}
	if !strings.Contains(page, configPlaceholder) {
		return "", fmt.Errorf("jsprobe: 페이지에 %s 자리가 없음", configPlaceholder)
	}
	return strings.Replace(page, configPlaceholder, string(cfg), 1), nil
}

// Submission은 브라우저가 /collect로 보내는 본문입니다.
type Submission struct {
	Token string `json:"token"`
	Result
}
