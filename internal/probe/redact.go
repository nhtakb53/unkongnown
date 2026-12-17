package probe

import (
	"net/http"
	"strings"
)

// 계측 캡처는 파일로 저장되고 저장소에 커밋됩니다. 그런데 브라우저는
// 자격증명을 실어 보냅니다.
//
// 특히 쿠키가 위험합니다. 쿠키는 포트가 아니라 호스트 단위로 범위가
// 정해지므로, localhost의 다른 애플리케이션이 심은 세션 쿠키가 우리
// 프로브 서버(localhost:8443)로 그대로 전송됩니다. 실제로 초기 기준선
// 파일에 개발 중이던 앱의 관리자 JWT가 통째로 저장되어 있었습니다.
//
// 지문 관점에서 필요한 것은 "어떤 쿠키가 몇 개 있는가"이지 그 값이
// 아닙니다. 이름과 개수는 남기고 값만 지웁니다.

// redactedValue는 지워진 자리에 남기는 표시입니다.
const redactedValue = "<redacted>"

// sensitiveHeaders는 값을 지울 헤더입니다.
var sensitiveHeaders = map[string]bool{
	"Cookie":              true,
	"Authorization":       true,
	"Proxy-Authorization": true,
}

// redactHeaders는 민감한 헤더의 값을 지운 사본을 돌려줍니다.
// 원본 http.Header는 건드리지 않습니다.
func redactHeaders(in http.Header) map[string][]string {
	out := make(map[string][]string, len(in))
	for name, values := range in {
		if !sensitiveHeaders[name] {
			out[name] = append([]string(nil), values...)
			continue
		}
		red := make([]string, len(values))
		for i, v := range values {
			red[i] = redactValue(name, v)
		}
		out[name] = red
	}
	return out
}

// redactValue는 헤더 값에서 비밀만 지웁니다.
func redactValue(name, value string) string {
	if name != "Cookie" {
		// "Bearer xyz" 같은 형태에서 스킴만 남깁니다.
		if scheme, _, ok := strings.Cut(value, " "); ok {
			return scheme + " " + redactedValue
		}
		return redactedValue
	}

	// 쿠키는 이름과 개수가 지문이므로 남기고 값만 지웁니다.
	parts := strings.Split(value, ";")
	for i, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			continue
		}
		cookieName, _, ok := strings.Cut(trimmed, "=")
		if !ok {
			parts[i] = redactedValue
			continue
		}
		parts[i] = cookieName + "=" + redactedValue
	}
	return strings.Join(parts, "; ")
}
