package probe

import (
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nhtakb53/unkongnown/internal/browser"
	"github.com/nhtakb53/unkongnown/internal/h1fp"
	"github.com/nhtakb53/unkongnown/internal/h2fp"
	"github.com/nhtakb53/unkongnown/internal/jsprobe"
)

// Capture는 한 번의 접속에서 수집한 지문 전체입니다.
// 이 구조체를 JSON으로 떨군 것이 골든 파일이 됩니다.
type Capture struct {
	// Label은 이 캡처가 무엇인지 사람이 알아보기 위한 이름입니다.
	// 예: "Chrome 151 수동", "unkongnown Engine B".
	Label      string    `json:"label,omitempty"`
	CapturedAt time.Time `json:"captured_at"`

	// Browser는 이 캡처를 만든 브라우저의 버전입니다.
	//
	// UA에는 major만 실리고 나머지가 0으로 뭉개지므로, 어느 빌드에서
	// 뜬 것인지는 여기에만 남습니다. 나중에 골든이 낡았는지 판단하는
	// 근거가 됩니다.
	Browser *browser.Version `json:"browser,omitempty"`

	Network *Network `json:"network"`

	// HTTP2는 HTTP/2로 붙은 연결에서만 채워집니다.
	HTTP2 *h2fp.Fingerprint `json:"http2,omitempty"`

	// HTTP1은 HTTP/1.1로 붙은 연결에서만 채워집니다.
	// 헤더 순서와 대소문자를 담습니다.
	HTTP1 *h1fp.Fingerprint `json:"http1,omitempty"`

	HTTP *HTTP `json:"http"`

	// JS는 브라우저 안에서 실행한 프로브 결과입니다(2~4층).
	// JS를 실행하지 않는 클라이언트로 캡처하면 비어 있습니다.
	JS *jsprobe.Result `json:"js,omitempty"`
}

// BrowserMajor는 이 캡처를 만든 브라우저의 major 버전입니다.
//
// Browser 필드가 있으면 그것을 쓰고, 없으면 UA에서 뽑습니다. 예전에 뜬
// 골든에는 Browser 필드가 없어서 물러설 곳이 필요합니다. UA에는 major만
// 실리지만 낡았는지 판단하는 데는 그것으로 충분합니다.
//
// 알 수 없으면 0입니다. 0을 "같다"로 취급하면 비교가 늘 통과하므로,
// 호출자가 0을 따로 다뤄야 합니다.
func (c *Capture) BrowserMajor() int {
	if c == nil {
		return 0
	}
	if c.Browser != nil && c.Browser.Major != 0 {
		return c.Browser.Major
	}
	if c.HTTP == nil {
		return 0
	}
	return majorFromUA(c.HTTP.UserAgent)
}

// majorFromUA는 "Chrome/151.0.0.0"에서 151을 뽑습니다.
func majorFromUA(ua string) int {
	const marker = "Chrome/"
	i := strings.Index(ua, marker)
	if i < 0 {
		return 0
	}
	rest := ua[i+len(marker):]
	end := strings.IndexAny(rest, ". ")
	if end < 0 {
		// 버전이 문자열 끝인 경우입니다("Chrome/151"). 진짜 Chrome은 뒤에
		// 늘 " Safari/..."가 붙지만, 여기서 0을 돌려주면 "버전을 모른다"가
		// 되어 낡음 경고가 조용히 사라집니다.
		end = len(rest)
	}
	if end == 0 {
		return 0
	}
	n, err := strconv.Atoi(rest[:end])
	if err != nil {
		return 0
	}
	return n
}

// HTTP는 요청에서 관찰한 1층(애플리케이션 헤더) 정보입니다.
type HTTP struct {
	Proto     string `json:"proto"`
	Method    string `json:"method"`
	Host      string `json:"host"`
	Path      string `json:"path"`
	UserAgent string `json:"user_agent"`

	// HeaderNames는 정렬된 헤더 이름 목록입니다. 어떤 헤더가 있고 없는지를
	// 집합으로 비교할 때 씁니다.
	HeaderNames []string `json:"header_names"`

	// HeaderOrder는 실제 전송 순서입니다. 순서 자체도 지문이므로 따로 둡니다.
	// HTTP/2 프레임을 직접 파싱해야 알 수 있어서, h2 연결에서만 채워집니다.
	HeaderOrder []string `json:"header_order,omitempty"`

	Headers map[string][]string `json:"headers"`
}

// NewCapture는 요청과 그 요청을 실어 온 연결에서 캡처를 조립합니다.
func NewCapture(r *http.Request, label string) (*Capture, error) {
	n, ok := NetworkFrom(r.Context())
	if !ok {
		return nil, fmt.Errorf("probe: 요청 컨텍스트에 네트워크 지문이 없음")
	}

	names := make([]string, 0, len(r.Header))
	for k := range r.Header {
		names = append(names, k)
	}
	sort.Strings(names)

	c := &Capture{
		Label:      label,
		CapturedAt: time.Now(),
		Network:    n,
		HTTP: &HTTP{
			Proto:       r.Proto,
			Method:      r.Method,
			Host:        r.Host,
			Path:        r.URL.Path,
			UserAgent:   r.UserAgent(),
			HeaderNames: names,
			// 값을 그대로 저장하면 다른 앱의 세션 쿠키까지 파일에 남습니다.
			Headers: redactHeaders(r.Header),
		},
	}

	// HTTP/2로 붙었다면 도청 버퍼에서 프레임 지문을 뽑습니다.
	//
	// 실패는 치명적이지 않습니다. 프레임이 아직 다 도착하지 않았거나
	// HTTP/1.1로 붙은 경우이므로, HTTP2를 비워둔 채로 나머지를 돌려줍니다.
	if t, ok := appTapFrom(r.Context()); ok {
		// 경로로 요청을 골라야 합니다. 브라우저는 연결 하나로 여러
		// 요청을 보내는데, 첫 프레임만 보면 두 번째 요청부터 첫 요청의
		// 순서가 다시 나옵니다.
		if fp, err := h2fp.ParseRequest(t.Recorded(), r.URL.RequestURI()); err == nil {
			c.HTTP2 = fp
			// 실제 전송 순서는 여기서만 알 수 있습니다.
			// Go의 http.Header는 map이라 순서를 잃어버립니다.
			c.HTTP.HeaderOrder = fp.HeaderOrder
		}
	}

	// HTTP/1.1로 붙었으면 평문 요청에서 직접 뽑습니다.
	//
	// h1은 헤더 이름의 대소문자도 지문입니다. h2는 소문자로 강제되어
	// 그 축이 없지만 h1은 클라이언트마다 다릅니다.
	if r.ProtoMajor == 1 {
		if t, ok := appTapFrom(r.Context()); ok {
			if fp, err := h1fp.Parse(t.Recorded()); err == nil {
				c.HTTP1 = fp
				c.HTTP.HeaderOrder = fp.HeaderOrder
			}
		}
	}

	return c, nil
}
