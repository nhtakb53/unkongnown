package enginea

import (
	"context"
	"encoding/hex"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"sync"
	"time"

	utls "github.com/refraction-networking/utls"
	"golang.org/x/net/publicsuffix"
)

// ML-DSA 서명 알고리즘 (사후양자).
//
// Chrome 151부터 이 셋을 서명 알고리즘 목록 *맨 앞*에 실어 보냅니다.
// uTLS 1.8.2의 Chrome_133 프리셋에는 없습니다. 18버전 차이가 정확히
// 여기서 납니다.
//
// 실측으로 좁힌 결과입니다. Chrome_133은 골든과 암호군·확장이 이미
// 완전히 같고, JA4의 앞 두 구획(t13d1516h2_8daaf6152771)까지 일치합니다.
// 어긋나는 것은 세 번째 구획뿐이고, 그 원인이 이 셋의 부재였습니다.
const (
	sigMLDSA44 utls.SignatureScheme = 0x0904
	sigMLDSA65 utls.SignatureScheme = 0x0905
	sigMLDSA87 utls.SignatureScheme = 0x0906
)

// basePreset은 출발점으로 삼는 uTLS 프리셋입니다.
//
// 실측에서 골든에 가장 가까웠습니다(3구획 중 2구획 일치). 나머지
// 프리셋은 1구획씩만 맞았습니다.
var basePreset = utls.HelloChrome_133

// Trust Anchor Identifiers 확장 (IETF 초안 draft-ietf-tls-trust-anchor-ids).
//
// Chrome 152부터 보내는 확장입니다. 151과 152의 ClientHello 차이는 이
// 하나뿐이라(실측, NOTES.md "151 → 152"), 이것이 빠지면 확장 개수가
// 16→17로 어긋나 JA4의 첫 구획부터 달라집니다.
//
// 본문은 클라이언트가 아는 신뢰 앵커 ID 목록이며 Chrome 루트 스토어에서
// 옵니다. 헤드리스 Chrome 154.0.8037.98을 빈 리스너로 보내 받은 바이트를
// 그대로 실었고, 연결마다 같았습니다. 152 때의 206바이트와 달리 186바이트로,
// ID 넷이 빠지고 순서가 정렬됐습니다(NOTES.md "152 → 154"). 159.0.8154.59도
// 같은 방법으로 다시 쟀고 바이트까지 같았습니다. JA4는 확장 종류만 보므로
// 이 본문이 낡아도 골든 대조에는 안 드러납니다. 골든을 새 major로 뜰
// 때마다 습관처럼 다시 재야 합니다.
const extTrustAnchorIDs uint16 = 0xca34

var trustAnchorIDs = mustHex(
	"00b80582df1302010582df1302060582df13020d0582df13020e0582df13020f0582df1302120582df130213" +
		"0582df13021408839a648c9b2d010708839a648c9b2d010808839a648c9b2d010908839a648c9b2d010a0883" +
		"9a648c9b2d010b08839a648c9b2d010c08839a648c9b2d010d08839a648c9b2d011208839a648c9b2d011304" +
		"d679090104d679090404d679090504d679090604d679090704d679090804d679090a04d679090b04d679090c" +
		"04d679090d04d679090f")

func mustHex(s string) []byte {
	b, err := hex.DecodeString(s)
	if err != nil {
		panic("enginea: trustAnchorIDs hex: " + err.Error())
	}
	return b
}

// Options는 Engine A 설정입니다.
type Options struct {
	// InsecureSkipVerify는 자체 서명 인증서를 받아들입니다.
	// 로컬 계측 서버에 붙을 때만 씁니다.
	InsecureSkipVerify bool

	// Timeout은 요청 하나에 허용할 시간입니다. 0이면 30초.
	Timeout time.Duration

	// NoPQSignatures가 참이면 ML-DSA 보정을 하지 않습니다.
	// 대조 실험용입니다. 평소에는 꺼 두어야 합니다.
	NoPQSignatures bool

	// NoTrustAnchorIDs가 참이면 Trust Anchor Identifiers 확장을 싣지 않습니다.
	// 역시 대조 실험용입니다.
	NoTrustAnchorIDs bool

	// AcceptLanguage를 지정하면 그 값을 씁니다.
	// 비우면 골든과 같은 값을 씁니다.
	AcceptLanguage string

	// UserAgent를 지정하면 그 값을 씁니다. 비우면 Chrome 159.
	//
	// 바꾸려면 sec-ch-ua도 함께 바꿔야 합니다. 둘이 어긋나면 그 자체가
	// 신호입니다. UA는 151인데 클라이언트 힌트는 120이라고 말하는
	// 브라우저는 없습니다.
	UserAgent string

	// SecCHUA를 지정하면 그 값을 씁니다.
	SecCHUA string

	// NoCookies가 참이면 쿠키를 저장하지 않습니다.
	//
	// 기본은 저장입니다. 쿠키를 안 받는 브라우저는 없고, 로그인이 필요한
	// 흐름은 저장 없이는 아예 진행되지 않습니다.
	NoCookies bool

	// Proxy를 지정하면 그 프록시를 통해 나갑니다.
	//
	//	"http://127.0.0.1:8080"
	//	"http://사용자:암호@프록시:3128"
	//	"127.0.0.1:8080"        (스킴을 빼면 http로 봅니다)
	//
	// CONNECT로 관만 뚫고 그 위에서 우리가 직접 TLS를 맺습니다. 그래야
	// 0층 지문이 프록시 것이 아니라 우리 것으로 갑니다.
	//
	// SOCKS5는 아직 안 됩니다.
	Proxy string

	// NoAutoReferer가 참이면 리퍼러를 자동으로 붙이지 않습니다.
	//
	// 기본은 자동입니다. 붙이지 않으면 두 번째 요청부터
	// sec-fetch-site가 계속 none으로 나가는데, 매 요청이 "사용자가
	// 주소를 직접 쳤다"고 말하는 브라우저는 없습니다.
	NoAutoReferer bool
}

// Client는 브라우저 없이 Chrome 지문으로 말하는 HTTP 클라이언트입니다.
//
// 여러 고루틴에서 함께 써도 됩니다.
type Client struct {
	opts    Options
	http    *http.Client
	tr      *h2RoundTripper
	h1      *h1Transport
	referer refererTracker

	protoMu sync.Mutex
	proto   map[string]string

	proxy    *url.URL
	proxyErr error
}

// RoundTrip은 협상된 프로토콜에 맞는 경로로 보냅니다.
//
// 사이트가 h2를 광고하면 h2로, 아니면 h1으로 갑니다. 둘 다 Chrome의
// 1층 지문을 냅니다. 다만 h1과 h2는 지문 자체가 다르므로 각각
// 맞춰야 합니다.
func (c *Client) RoundTrip(req *http.Request) (*http.Response, error) {
	addr := addrOf(req.URL)

	// 어떤 프로토콜인지는 붙어 봐야 압니다. 먼저 h2 경로에 물어보고,
	// 그쪽이 h1이라고 하면 h1으로 넘깁니다.
	proto, err := c.negotiated(req.Context(), addr)
	if err != nil {
		return nil, err
	}
	// 헤더는 프로토콜을 안 뒤에 붙입니다. h1과 h2는 보내는 헤더 자체가
	// 다릅니다. h1은 Connection을 보내고 Priority를 안 보냅니다.
	c.applyHeaders(req, proto)

	if proto == "h2" {
		return c.tr.RoundTrip(req)
	}
	return c.roundTripH1(req, addr)
}

// negotiated는 이 주소가 어떤 프로토콜을 쓰는지 알아냅니다.
//
// 한 번 알아내면 기억합니다. 요청마다 다시 붙어 볼 이유가 없고,
// 그러면 연결도 낭비됩니다.
func (c *Client) negotiated(ctx context.Context, addr string) (string, error) {
	c.protoMu.Lock()
	if p, ok := c.proto[addr]; ok {
		c.protoMu.Unlock()
		return p, nil
	}
	c.protoMu.Unlock()

	conn, err := c.dialTLS(ctx, addr)
	if err != nil {
		return "", err
	}
	p := "http/1.1"
	if u, ok := conn.(interface {
		ConnectionState() utls.ConnectionState
	}); ok && u.ConnectionState().NegotiatedProtocol == "h2" {
		p = "h2"
	}

	c.protoMu.Lock()
	if c.proto == nil {
		c.proto = map[string]string{}
	}
	c.proto[addr] = p
	c.protoMu.Unlock()

	// 알아보려고 맺은 연결을 버리지 않습니다. h1이면 바로 씁니다.
	if p == "h1" || p == "http/1.1" {
		c.h1.adopt(addr, conn)
		return p, nil
	}
	conn.Close()
	return p, nil
}

func (c *Client) roundTripH1(req *http.Request, addr string) (*http.Response, error) {
	h, err := c.h1.get(addr, func() (net.Conn, error) {
		return c.dialTLS(req.Context(), addr)
	})
	if err != nil {
		return nil, err
	}
	resp, err := h.RoundTrip(req)
	if err != nil {
		// 돌려쓰려던 연결이 죽었을 수 있습니다. 한 번만 다시 맺습니다.
		h2, derr := c.h1.get(addr, func() (net.Conn, error) {
			return c.dialTLS(req.Context(), addr)
		})
		if derr != nil {
			return nil, err
		}
		return h2.RoundTrip(req)
	}
	return resp, nil
}

// New는 Engine A 클라이언트를 만듭니다.
//
// 설정이 잘못됐으면 첫 요청에서 오류가 납니다. 프록시 주소가 그런
// 경우인데, 만들 때 조용히 무시하면 프록시를 안 타고 직접 나가면서도
// 성공한 것처럼 보입니다.
func New(opts Options) *Client {
	if opts.Timeout == 0 {
		opts.Timeout = 30 * time.Second
	}
	c := &Client{opts: opts}
	c.proxy, c.proxyErr = parseProxy(opts.Proxy)

	// x/net/http2의 Transport를 쓰지 않습니다. SETTINGS·WINDOW_UPDATE·
	// 유사헤더 순서·헤더 순서가 전부 내부에 박혀 있어 1층 지문을 맞출
	// 수 없습니다(실측). h2client.go의 얇은 클라이언트를 씁니다.
	//
	// h1도 마찬가지입니다. net/http는 헤더 이름을 정규화하고 알파벳으로
	// 정렬해서 Chrome과 전혀 다릅니다.
	c.tr = newH2RoundTripper(c.dialTLS)
	c.h1 = newH1Transport()
	c.http = &http.Client{Transport: c, Timeout: opts.Timeout}

	if !opts.NoCookies {
		// 공개 접미사 목록을 써야 "example.co.kr"에 심은 쿠키가
		// "co.kr" 전체로 새지 않습니다.
		jar, err := cookiejar.New(&cookiejar.Options{PublicSuffixList: publicsuffix.List})
		if err == nil {
			c.http.Jar = jar
		}
	}
	return c
}

// Jar는 쿠키 저장소입니다. NoCookies면 nil입니다.
//
// 로그인 세션을 미리 심거나 꺼내 볼 때 씁니다.
func (c *Client) Jar() http.CookieJar { return c.http.Jar }

// Close는 유휴 연결을 정리합니다.
func (c *Client) Close() {
	c.tr.closeIdle()
	c.h1.closeIdle()
}

// dialTLS는 uTLS로 Chrome ClientHello를 흉내 내 붙습니다.
func (c *Client) dialTLS(ctx context.Context, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		host = addr
	}

	if c.proxyErr != nil {
		return nil, c.proxyErr
	}

	var raw net.Conn
	if c.proxy != nil {
		raw, err = dialProxy(ctx, c.proxy, addr)
	} else {
		d := &net.Dialer{Timeout: 10 * time.Second}
		raw, err = d.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return nil, err
	}

	spec, err := chromeSpec(c.opts.NoPQSignatures, c.opts.NoTrustAnchorIDs)
	if err != nil {
		raw.Close()
		return nil, err
	}

	u := utls.UClient(raw, &utls.Config{
		ServerName:         host,
		InsecureSkipVerify: c.opts.InsecureSkipVerify,
		NextProtos:         []string{"h2", "http/1.1"},
	}, utls.HelloCustom)

	if err := u.ApplyPreset(spec); err != nil {
		raw.Close()
		return nil, fmt.Errorf("enginea: 스펙 적용: %w", err)
	}
	if err := u.HandshakeContext(ctx); err != nil {
		raw.Close()
		return nil, fmt.Errorf("enginea: 핸드셰이크: %w", err)
	}

	return u, nil
}

// chromeSpec은 Chrome 159에 맞춘 ClientHello 스펙을 만듭니다.
//
// 프리셋(133)에 두 가지 보정을 얹습니다. ML-DSA 서명(151부터)과 Trust
// Anchor Identifiers 확장(152부터)입니다. 각각 끄면 골든과 어긋나야
// 하고, 그것을 시험이 지킵니다. 껐는데도 같다면 보정이 하는 일이 없는 것입니다.
func chromeSpec(noPQ, noTAI bool) (*utls.ClientHelloSpec, error) {
	spec, err := utls.UTLSIdToSpec(basePreset)
	if err != nil {
		return nil, fmt.Errorf("enginea: 프리셋 로드: %w", err)
	}
	if !noPQ {
		if err := addPQSignatures(&spec); err != nil {
			return nil, err
		}
	}
	if !noTAI {
		addTrustAnchorIDs(&spec)
	}
	return &spec, nil
}

// addTrustAnchorIDs는 Trust Anchor Identifiers 확장을 넣습니다.
//
// 자리는 정해져 있지 않습니다. Chrome은 110부터 GREASE·padding을 뺀
// 확장 순서를 연결마다 섞고, JA4도 정렬해서 재므로 위치는 지문이
// 아닙니다. 다만 늘 같은 자리에 두면 그것이 우리만의 표식이 되므로,
// 넣은 뒤 uTLS의 Chrome 셔플을 한 번 더 돌립니다.
func addTrustAnchorIDs(spec *utls.ClientHelloSpec) {
	for _, ext := range spec.Extensions {
		if g, ok := ext.(*utls.GenericExtension); ok && g.Id == extTrustAnchorIDs {
			return
		}
	}
	// 마지막이 GREASE/padding이면 그 앞에 둡니다. 셔플이 그 둘은 자리를
	// 지키므로, 뒤에 붙이면 늘 끝에서 두 번째 밖으로 못 나갑니다.
	tai := &utls.GenericExtension{Id: extTrustAnchorIDs, Data: trustAnchorIDs}
	exts := spec.Extensions
	at := len(exts)
	for at > 0 {
		switch exts[at-1].(type) {
		case *utls.UtlsGREASEExtension, *utls.UtlsPaddingExtension, utls.PreSharedKeyExtension:
			at--
			continue
		}
		break
	}
	exts = append(exts[:at], append([]utls.TLSExtension{tai}, exts[at:]...)...)
	spec.Extensions = utls.ShuffleChromeTLSExtensions(exts)
}

// addPQSignatures는 서명 알고리즘 목록 맨 앞에 ML-DSA 셋을 넣습니다.
//
// 순서가 중요합니다. JA4는 서명 알고리즘을 정렬하지 않고 보낸 순서
// 그대로 씁니다. 뒤에 붙이면 해시가 여전히 어긋납니다.
func addPQSignatures(spec *utls.ClientHelloSpec) error {
	pq := []utls.SignatureScheme{sigMLDSA44, sigMLDSA65, sigMLDSA87}

	for _, ext := range spec.Extensions {
		sig, ok := ext.(*utls.SignatureAlgorithmsExtension)
		if !ok {
			continue
		}
		// 이미 들어 있으면 두 번 넣지 않습니다.
		if len(sig.SupportedSignatureAlgorithms) > 0 &&
			sig.SupportedSignatureAlgorithms[0] == sigMLDSA44 {
			return nil
		}
		sig.SupportedSignatureAlgorithms = append(pq, sig.SupportedSignatureAlgorithms...)
		return nil
	}
	return fmt.Errorf("enginea: 프리셋에 서명 알고리즘 확장이 없습니다")
}

// Do는 요청을 보냅니다.
//
// 브라우징 맥락(리퍼러·sec-fetch-site)을 채우고, 쿠키 저장소가 있으면
// 쿠키도 함께 실립니다. 호출자가 이미 정한 헤더는 건드리지 않습니다.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	c.prepare(req)

	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	// 리다이렉트를 따라갔다면 최종 도착지를 기억해야 합니다.
	// 처음 요청한 주소를 기억하면 다음 리퍼러가 틀립니다.
	if resp.Request != nil && resp.Request.URL != nil {
		c.remember(resp.Request.URL)
	} else {
		c.remember(req.URL)
	}
	return resp, nil
}

// Get은 편의 함수입니다.
func (c *Client) Get(ctx context.Context, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	return c.Do(req)
}

// 기본 헤더 값입니다. 골든(사람이 직접 연 Chrome 159)에서 그대로 옮겼습니다.
//
// 짐작으로 적었다가 골든 대조에서 두 개가 어긋났습니다. Accept-Language와
// Sec-Ch-Ua는 그럴듯해 보여도 실제 값과 달랐습니다. 지문은 그럴듯함이
// 아니라 일치가 기준입니다.
const (
	defaultUserAgent = "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) " +
		"AppleWebKit/537.36 (KHTML, like Gecko) Chrome/159.0.0.0 Safari/537.36"

	// GREASE 브랜드("Not?A_Brand")의 구두점과 순서는 Chrome 버전마다
	// 바뀝니다. 골든에서 관측한 그대로 씁니다.
	//   151: "Not=A?Brand";v="99", "Google Chrome";v="151", "Chromium";v="151"
	//   152: "Chromium";v="152", "Not?A_Brand";v="24", "Google Chrome";v="152"
	//   154: "Chromium";v="154", "Google Chrome";v="154", "Not A(Brand";v="99"
	//   159: "Google Chrome";v="159", "Not/A)Brand";v="8", "Chromium";v="159"
	defaultSecCHUA = `"Google Chrome";v="159", "Not/A)Brand";v="8", "Chromium";v="159"`

	defaultAcceptLanguage = "ko,en-US;q=0.9,en;q=0.8"

	// image/jxl은 159 골든에서 처음 보였습니다. 154에는 없었습니다.
	defaultAccept = "text/html,application/xhtml+xml,application/xml;q=0.9," +
		"image/jxl,image/avif,image/webp,image/apng,*/*;q=0.8,application/signed-exchange;v=b3;q=0.7"
)

// applyHeaders는 호출자가 정하지 않은 헤더만 채웁니다.
//
// 값만 정합니다. 순서는 h2client.go의 chromeHeaderOrder가 정합니다.
// Go의 http.Header는 맵이라 여기에 순서를 담을 수 없습니다.
func (c *Client) applyHeaders(req *http.Request, proto string) {
	ua := or(c.opts.UserAgent, defaultUserAgent)
	chua := or(c.opts.SecCHUA, defaultSecCHUA)
	lang := or(c.opts.AcceptLanguage, defaultAcceptLanguage)

	pairs := [][2]string{
		{"sec-ch-ua", chua},
		{"sec-ch-ua-mobile", "?0"},
		{"sec-ch-ua-platform", `"macOS"`},
		{"upgrade-insecure-requests", "1"},
		{"user-agent", ua},
		{"accept", defaultAccept},
		{"sec-fetch-site", secFetchSite(req.Header.Get("referer"), req.URL)},
		{"sec-fetch-mode", "navigate"},
		{"sec-fetch-user", "?1"},
		{"sec-fetch-dest", "document"},
		{"accept-encoding", "gzip, deflate, br, zstd"},
		{"accept-language", lang},
	}

	// 프로토콜마다 다른 것 (실측).
	//
	// h1은 Connection: keep-alive를 보내고 Priority를 안 보냅니다.
	// h2는 반대입니다. Connection은 h2에서 금지된 헤더이고, 우선순위는
	// priority 헤더로 전합니다.
	if proto == "h2" {
		pairs = append(pairs, [2]string{"priority", "u=0, i"})
	} else {
		pairs = append(pairs, [2]string{"Connection", "keep-alive"})
	}

	for _, kv := range pairs {
		if req.Header.Get(kv[0]) == "" {
			req.Header.Set(kv[0], kv[1])
		}
	}
}

func or(v, fallback string) string {
	if v != "" {
		return v
	}
	return fallback
}

// addrOf는 URL에서 접속 주소를 뽑습니다. 포트가 없으면 443입니다.
func addrOf(u *url.URL) string {
	if u.Port() != "" {
		return u.Host
	}
	return net.JoinHostPort(u.Hostname(), "443")
}
