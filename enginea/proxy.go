package enginea

import (
	"bufio"
	"context"
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// 프록시를 통해 나가기.
//
// # 왜 net/http에 맡길 수 없는가
//
// Transport에 Proxy를 주면 알아서 해 줍니다. 그런데 우리는 Transport를
// 안 씁니다 — 1층 지문을 맞추려고 직접 쓰기 때문입니다. 프록시 협상도
// 우리 몫입니다.
//
// # 왜 CONNECT인가
//
// TLS 안쪽을 프록시가 보면 안 됩니다. 보면 프록시가 TLS를 다시 맺고,
// 그러면 대상 서버가 보는 ClientHello는 우리 것이 아니라 프록시
// 것입니다. 0층 지문이 통째로 날아갑니다.
//
// CONNECT는 프록시에게 "이 주소로 관만 뚫어 달라"고 하는 것입니다.
// 그 관 위에서 우리가 직접 TLS를 맺으므로 지문이 그대로 갑니다.

// dialProxy는 프록시를 통해 대상 주소까지 연결을 뚫습니다.
//
// 돌려주는 연결은 아직 평문입니다. 호출자가 그 위에 TLS를 맺습니다.
func dialProxy(ctx context.Context, proxy *url.URL, target string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second}

	proxyAddr := proxy.Host
	if proxy.Port() == "" {
		proxyAddr = net.JoinHostPort(proxy.Hostname(), defaultProxyPort(proxy.Scheme))
	}

	raw, err := d.DialContext(ctx, "tcp", proxyAddr)
	if err != nil {
		return nil, fmt.Errorf("enginea: 프록시 %s에 붙기: %w", proxyAddr, err)
	}

	if err := connectThrough(ctx, raw, proxy, target); err != nil {
		raw.Close()
		return nil, err
	}
	return raw, nil
}

func defaultProxyPort(scheme string) string {
	if scheme == "https" {
		return "443"
	}
	return "8080"
}

// connectThrough는 CONNECT 요청을 보내고 응답을 확인합니다.
func connectThrough(ctx context.Context, c net.Conn, proxy *url.URL, target string) error {
	if dl, ok := ctx.Deadline(); ok {
		_ = c.SetDeadline(dl)
		defer c.SetDeadline(time.Time{})
	}

	var b strings.Builder
	fmt.Fprintf(&b, "CONNECT %s HTTP/1.1\r\n", target)
	fmt.Fprintf(&b, "Host: %s\r\n", target)
	// Chrome도 이 둘을 보냅니다. 프록시가 보는 것도 지문이므로 맞춥니다.
	fmt.Fprintf(&b, "Proxy-Connection: keep-alive\r\n")
	fmt.Fprintf(&b, "User-Agent: %s\r\n", defaultUserAgent)

	if u := proxy.User; u != nil {
		pw, _ := u.Password()
		cred := base64.StdEncoding.EncodeToString([]byte(u.Username() + ":" + pw))
		fmt.Fprintf(&b, "Proxy-Authorization: Basic %s\r\n", cred)
	}
	b.WriteString("\r\n")

	if _, err := c.Write([]byte(b.String())); err != nil {
		return fmt.Errorf("enginea: CONNECT 보내기: %w", err)
	}

	// 응답은 http.ReadResponse로 읽습니다. 직접 파싱할 이유가 없습니다.
	br := bufio.NewReader(c)
	req := &http.Request{Method: http.MethodConnect}
	resp, err := http.ReadResponse(br, req)
	if err != nil {
		return fmt.Errorf("enginea: CONNECT 응답: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		// 인증 실패와 거절은 고칠 곳이 다릅니다. 상태를 그대로 실어야
		// 무엇이 문제인지 압니다.
		return fmt.Errorf("enginea: 프록시가 %s로 가는 관을 거절했습니다: %s",
			target, resp.Status)
	}

	// ReadResponse가 버퍼에 읽어 둔 것이 남아 있으면 안 됩니다. 남아
	// 있는데 버리면 TLS 핸드셰이크의 첫 바이트를 잃습니다.
	if br.Buffered() > 0 {
		return fmt.Errorf("enginea: 프록시가 CONNECT 응답 뒤에 %d바이트를 더 보냈습니다",
			br.Buffered())
	}
	return nil
}

// parseProxy는 설정 문자열을 확인합니다.
//
// 스킴이 없으면 http로 봅니다. "127.0.0.1:8080"처럼 적는 것이 흔합니다.
func parseProxy(s string) (*url.URL, error) {
	if s == "" {
		return nil, nil
	}
	if !strings.Contains(s, "://") {
		s = "http://" + s
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, fmt.Errorf("enginea: 프록시 주소: %w", err)
	}
	switch u.Scheme {
	case "http", "https":
	case "socks5", "socks5h":
		// SOCKS5는 CONNECT와 협상 방식이 다릅니다. 지원한다고 해 놓고
		// 엉뚱하게 동작하느니 못 한다고 말하는 편이 낫습니다.
		return nil, fmt.Errorf("enginea: SOCKS5는 아직 지원하지 않습니다 (%s)", s)
	default:
		return nil, fmt.Errorf("enginea: 모르는 프록시 스킴 %q", u.Scheme)
	}
	if u.Hostname() == "" {
		return nil, fmt.Errorf("enginea: 프록시 주소에 호스트가 없습니다: %q", s)
	}
	return u, nil
}
