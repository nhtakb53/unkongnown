package enginea

import (
	"net/http"
	"net/url"
	"strings"
	"sync"

	"golang.org/x/net/publicsuffix"
)

// 브라우저처럼 이어서 요청하기.
//
// # 왜 필요한가
//
// 요청 하나만 보면 Engine A는 Chrome과 구분되지 않습니다. 그런데 두 번째
// 요청부터 갈라집니다. 진짜 Chrome을 몰아 재본 결과입니다.
//
//	Chrome   sec-fetch-site="same-origin"  cookie="sid=abc123"  referer=있음
//	Engine A sec-fetch-site="none"         cookie=""            referer=없음
//
// 매 요청이 sec-fetch-site: none인 브라우저는 없습니다. 그것은 "사용자가
// 주소를 직접 쳤다"는 뜻이라, 열 번 연속 그러면 그 자체가 신호입니다.
//
// # 무엇을 자동으로 하고 무엇을 안 하는가
//
// 리퍼러는 흐름의 의미를 담고 있어서 우리가 정할 수 없는 부분이 있습니다.
// 링크를 눌렀는지, 주소를 쳤는지, API를 부른 것인지에 따라 달라집니다.
// 그래서 호출자가 직접 정하면 그것을 존중하고, 정하지 않았을 때만
// 브라우저의 기본 정책을 흉내 냅니다.
//
// sec-fetch-site는 다릅니다. 리퍼러가 정해지면 거기서 기계적으로
// 유도되는 값이라 추측할 여지가 없습니다. 항상 계산해서 넣습니다.

// refererTracker는 직전에 간 곳을 기억합니다.
type refererTracker struct {
	mu   sync.Mutex
	last *url.URL
}

func (r *refererTracker) get() *url.URL {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.last
}

func (r *refererTracker) set(u *url.URL) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := *u
	r.last = &c
}

// refererFor는 Chrome의 기본 정책(strict-origin-when-cross-origin)으로
// 리퍼러 값을 만듭니다.
//
//	같은 출처        전체 URL
//	교차 출처        출처만 ("https://호스트/")
//	https → http    보내지 않음 (강등이므로)
//
// 전체 URL을 항상 보내면 경로가 새고, 항상 안 보내면 브라우저답지
// 않습니다. Chrome이 실제로 하는 절충이 이것입니다.
func refererFor(from, to *url.URL) string {
	if from == nil {
		return ""
	}
	if from.Scheme == "https" && to.Scheme == "http" {
		return ""
	}
	if sameOrigin(from, to) {
		// 프래그먼트와 인증 정보는 리퍼러에 싣지 않습니다.
		c := *from
		c.Fragment = ""
		c.User = nil
		return c.String()
	}
	return from.Scheme + "://" + from.Host + "/"
}

// secFetchSite는 리퍼러와 목적지의 관계를 말합니다.
//
//	none         리퍼러 없음 — 사용자가 직접 연 것
//	same-origin  스킴·호스트·포트가 모두 같음
//	same-site    스킴과 등록 가능 도메인이 같음
//	cross-site   그 외
//
// 출처와 사이트는 다릅니다. 사이트에는 포트가 들어가지 않으므로,
// example.com:443과 example.com:8443은 출처는 달라도 같은 사이트입니다.
func secFetchSite(referer string, to *url.URL) string {
	if referer == "" {
		return "none"
	}
	from, err := url.Parse(referer)
	if err != nil || from.Host == "" {
		return "none"
	}
	switch {
	case sameOrigin(from, to):
		return "same-origin"
	case sameSite(from, to):
		return "same-site"
	default:
		return "cross-site"
	}
}

func sameOrigin(a, b *url.URL) bool {
	return a.Scheme == b.Scheme && canonicalHost(a) == canonicalHost(b)
}

// canonicalHost는 기본 포트를 생략해 비교할 수 있게 만듭니다.
// "example.com"과 "example.com:443"은 https에서 같은 출처입니다.
func canonicalHost(u *url.URL) string {
	host, port := u.Hostname(), u.Port()
	if port == "" || (u.Scheme == "https" && port == "443") ||
		(u.Scheme == "http" && port == "80") {
		return host
	}
	return host + ":" + port
}

// sameSite는 등록 가능 도메인이 같은지 봅니다.
//
// 스킴도 같아야 합니다. https와 http는 same-site가 아닙니다(schemeful
// same-site). 이것을 빼먹으면 강등된 요청을 같은 사이트로 잘못 말합니다.
func sameSite(a, b *url.URL) bool {
	if a.Scheme != b.Scheme {
		return false
	}
	ra, err1 := registrableDomain(a.Hostname())
	rb, err2 := registrableDomain(b.Hostname())
	if err1 != nil || err2 != nil {
		// 공개 접미사 목록에 없는 이름(localhost, IP, 내부 호스트)은
		// 호스트가 정확히 같을 때만 같은 사이트로 봅니다.
		return strings.EqualFold(a.Hostname(), b.Hostname())
	}
	return ra == rb
}

func registrableDomain(host string) (string, error) {
	return publicsuffix.EffectiveTLDPlusOne(strings.ToLower(host))
}

// prepare는 요청 하나에 브라우징 맥락(리퍼러)을 입힙니다.
//
// 나머지 헤더는 RoundTrip이 붙입니다. 프로토콜을 알아야 무엇을 보낼지
// 정해지는데, 여기서는 아직 모르기 때문입니다.
//
// 호출자가 이미 정한 값은 건드리지 않습니다.
func (c *Client) prepare(req *http.Request) {
	if c.opts.NoAutoReferer {
		return
	}
	if req.Header.Get("referer") == "" {
		if v := refererFor(c.referer.get(), req.URL); v != "" {
			req.Header.Set("referer", v)
		}
	}
}

// remember는 이번에 간 곳을 다음 리퍼러로 삼습니다.
func (c *Client) remember(u *url.URL) {
	if !c.opts.NoAutoReferer {
		c.referer.set(u)
	}
}
