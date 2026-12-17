package engine

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// 쿠키 다루기.
//
// # 왜 필요한가
//
// 테스트 스위트에서 제일 흔한 절약이 "한 번 로그인하고 세션 재사용"입니다.
// 쿠키를 읽고 쓸 수 없으면 테스트마다 로그인 흐름을 다시 밟아야 합니다.
// 스위트가 커질수록 그 값이 전체 시간을 지배합니다.
//
// # 왜 document.cookie로는 안 되는가
//
// HttpOnly 쿠키가 안 보입니다. 그런데 세션 쿠키는 거의 항상 HttpOnly라
// 정작 필요한 것을 못 봅니다. CDP의 Network.getCookies는 전부 봅니다.

// Cookie는 쿠키 하나입니다.
type Cookie struct {
	Name  string `json:"name"`
	Value string `json:"value"`

	Domain string `json:"domain,omitempty"`
	Path   string `json:"path,omitempty"`

	// Expires는 만료 시각입니다. 제로값이면 세션 쿠키입니다 —
	// 브라우저를 닫으면 사라집니다.
	Expires time.Time `json:"expires,omitempty"`

	HTTPOnly bool `json:"http_only,omitempty"`
	Secure   bool `json:"secure,omitempty"`

	// SameSite는 "Strict", "Lax", "None" 중 하나이거나 빈 문자열입니다.
	SameSite string `json:"same_site,omitempty"`
}

// cdpCookie는 CDP가 주고받는 모양입니다.
type cdpCookie struct {
	Name     string  `json:"name"`
	Value    string  `json:"value"`
	Domain   string  `json:"domain"`
	Path     string  `json:"path"`
	Expires  float64 `json:"expires"` // 유닉스 초. 세션 쿠키는 -1
	HTTPOnly bool    `json:"httpOnly"`
	Secure   bool    `json:"secure"`
	SameSite string  `json:"sameSite"`
}

func (c cdpCookie) toCookie() Cookie {
	out := Cookie{
		Name: c.Name, Value: c.Value, Domain: c.Domain, Path: c.Path,
		HTTPOnly: c.HTTPOnly, Secure: c.Secure, SameSite: c.SameSite,
	}
	// -1은 세션 쿠키입니다. 그것을 1969년으로 바꾸면 이미 만료된 것처럼
	// 보이므로 제로값으로 둡니다.
	if c.Expires > 0 {
		out.Expires = time.Unix(int64(c.Expires), 0)
	}
	return out
}

// Cookies는 현재 페이지에 해당하는 쿠키를 돌려줍니다.
//
// HttpOnly도 포함합니다. document.cookie로는 안 보이는 것들입니다.
func (s *Session) Cookies(ctx context.Context) ([]Cookie, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	var res struct {
		Cookies []cdpCookie `json:"cookies"`
	}
	if err := s.conn.Call(ctx, s.sessionID, "Network.getCookies", nil, &res); err != nil {
		return nil, fmt.Errorf("engine: 쿠키 읽기: %w", err)
	}

	out := make([]Cookie, 0, len(res.Cookies))
	for _, c := range res.Cookies {
		out = append(out, c.toCookie())
	}
	return out, nil
}

// Cookie는 이름으로 쿠키 하나를 찾습니다.
// 없으면 ok가 거짓입니다.
func (s *Session) Cookie(ctx context.Context, name string) (Cookie, bool, error) {
	cookies, err := s.Cookies(ctx)
	if err != nil {
		return Cookie{}, false, err
	}
	for _, c := range cookies {
		if c.Name == name {
			return c, true, nil
		}
	}
	return Cookie{}, false, nil
}

// SetCookies는 쿠키를 심습니다.
//
// Domain이 비어 있으면 현재 페이지의 호스트를 씁니다. 그래서 로그인
// 세션을 옮겨 심을 때 도메인을 일일이 적지 않아도 됩니다.
//
//	s.Navigate(ctx, "https://example.com/")
//	s.SetCookies(ctx, engine.Cookie{Name: "sid", Value: saved})
func (s *Session) SetCookies(ctx context.Context, cookies ...Cookie) error {
	if len(cookies) == 0 {
		return nil
	}
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	// 도메인이 없는 쿠키를 위해 현재 주소를 알아둡니다.
	var current string
	for _, c := range cookies {
		if c.Domain == "" {
			u, err := s.URL(ctx)
			if err != nil {
				return fmt.Errorf("engine: 쿠키를 심을 주소 확인: %w", err)
			}
			current = u
			break
		}
	}

	params := make([]map[string]any, 0, len(cookies))
	for _, c := range cookies {
		if c.Name == "" {
			return fmt.Errorf("engine: 이름 없는 쿠키는 심을 수 없습니다")
		}
		p := map[string]any{"name": c.Name, "value": c.Value}

		if c.Domain != "" {
			p["domain"] = c.Domain
			if c.Path != "" {
				p["path"] = c.Path
			}
		} else {
			// url을 주면 브라우저가 도메인과 경로를 알아서 정합니다.
			p["url"] = current
		}
		if !c.Expires.IsZero() {
			p["expires"] = c.Expires.Unix()
		}
		if c.HTTPOnly {
			p["httpOnly"] = true
		}
		if c.Secure {
			p["secure"] = true
		}
		if c.SameSite != "" {
			p["sameSite"] = c.SameSite
		}
		params = append(params, p)
	}

	err := s.conn.Call(ctx, s.sessionID, "Network.setCookies",
		map[string]any{"cookies": params}, nil)
	if err != nil {
		return fmt.Errorf("engine: 쿠키 심기: %w", err)
	}
	return nil
}

// ClearCookies는 브라우저의 쿠키를 전부 지웁니다.
//
// 이 탭만이 아니라 브라우저 전체입니다. 테스트 사이를 깨끗이 할 때 씁니다.
//
// 실제로 사라진 것을 확인하고 돌아옵니다. 지우라고 시키기만 하면 바로
// 뒤에서 읽었을 때 아직 남아 있을 수 있습니다 — 부하가 있을 때 실제로
// 그랬습니다. 호출자는 돌아왔을 때 깨끗하다고 믿을 수 있어야 합니다.
func (s *Session) ClearCookies(ctx context.Context) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	if err := s.conn.Call(ctx, s.sessionID, "Network.clearBrowserCookies", nil, nil); err != nil {
		return fmt.Errorf("engine: 쿠키 지우기: %w", err)
	}

	// 지운 뒤에도 남아 있는지 확인합니다. 지우기는 비동기라 곧바로
	// 세면 아직 있을 수 있습니다.
	return verifyCleared(ctx, s.opts.pollInterval(), s.conn.Done(), func() ([]cdpCookie, error) {
		var res struct {
			Cookies []cdpCookie `json:"cookies"`
		}
		if err := s.conn.Call(ctx, s.sessionID, "Network.getCookies", nil, &res); err != nil {
			return nil, err
		}
		return res.Cookies, nil
	})
}

// verifyCleared는 쿠키가 사라질 때까지 되묻습니다.
//
// read를 함수로 받는 것은 이 루프를 브라우저 없이 재기 위해서입니다.
// 브라우저로 재려다 한 번 실패했습니다 — 페이지가 쿠키를 되심게 만들어도
// 되심기 사이에는 빈 순간이 있고, 이 루프는 0을 보는 즉시 성공으로
// 끝냅니다. 그래서 시험이 기계 속도에 따라 갈렸습니다.
func verifyCleared(ctx context.Context, poll time.Duration, closed <-chan struct{}, read func() ([]cdpCookie, error)) error {
	var (
		// remaining은 마지막으로 성공한 읽기의 결과입니다.
		remaining []cdpCookie
		// ok는 한 번이라도 읽는 데 성공했는지입니다.
		ok bool
		// lastErr는 마지막 읽기 실패 이유입니다.
		lastErr error
	)
	for {
		got, err := read()
		if err != nil {
			lastErr = err
		} else {
			ok, remaining, lastErr = true, got, nil
			if len(remaining) == 0 {
				return nil
			}
		}

		select {
		case <-closed:
			return fmt.Errorf("engine: 쿠키 지우는 중 연결이 끊김")
		case <-ctx.Done():
			return clearFailure(ok, remaining, lastErr, ctx.Err())
		case <-time.After(poll):
		}
	}
}

// clearFailure는 쿠키를 못 지웠을 때의 오류를 만듭니다.
//
// # 왜 갈라서 말하는가
//
// 확인 자체가 실패한 것과 정말 남아 있는 것은 고칠 곳이 다릅니다. 앞의
// 것은 CDP 쪽을, 뒤의 것은 페이지 쪽을 봐야 합니다.
//
// # 왜 마지막 호출 하나로 판단하지 않는가
//
// 확인 호출은 지우기와 같은 ctx를 씁니다. 마감이 다가오면 마지막 호출은
// 거의 늘 마감에 잘립니다. 그것만 보면 방금까지 멀쩡히 읽고 있었어도
// "확인을 못 했다"로 뒤집힙니다 — 느린 러너에서 실제로 그렇게
// 뒤집혔습니다. 그래서 한 번이라도 읽었는지를 따로 봅니다.
func clearFailure(read bool, remaining []cdpCookie, lastErr, ctxErr error) error {
	if !read {
		return fmt.Errorf("engine: 쿠키가 지워졌는지 확인하지 못함: %w (마지막 오류: %v)",
			ctxErr, lastErr)
	}
	// 이름을 밝힙니다. 개수만 있으면 "누가 남았나"를 다시 찾아야 하고,
	// 대개 페이지가 계속 심고 있는 경우입니다. 값은 담지 않습니다 —
	// 오류는 로그로 흘러가고, 세션 쿠키 값이 거기 남으면 그것으로 남의
	// 세션에 들어갈 수 있습니다.
	return fmt.Errorf("engine: 쿠키가 지워지지 않음 (%d개 남음: %s): %w — 페이지가 계속 심고 있을 수 있습니다",
		len(remaining), cookieNames(remaining), ctxErr)
}

// cookieNames는 쿠키 이름만 이어 붙입니다.
//
// 값은 넣지 않습니다. 오류 메시지는 로그로 흘러가고, 세션 쿠키 값이
// 거기 남으면 그것으로 남의 세션에 들어갈 수 있습니다.
func cookieNames(cookies []cdpCookie) string {
	names := make([]string, 0, len(cookies))
	for _, c := range cookies {
		names = append(names, c.Name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}

// HTTPCookies는 net/http에 넘길 수 있는 모양으로 바꿉니다.
//
// 브라우저에서 얻은 세션을 Engine A나 평범한 HTTP 클라이언트로 옮길 때
// 씁니다.
func HTTPCookies(cookies []Cookie) []*http.Cookie {
	out := make([]*http.Cookie, 0, len(cookies))
	for _, c := range cookies {
		hc := &http.Cookie{
			Name: c.Name, Value: c.Value,
			Domain: c.Domain, Path: c.Path,
			HttpOnly: c.HTTPOnly, Secure: c.Secure,
		}
		if !c.Expires.IsZero() {
			hc.Expires = c.Expires
		}
		switch c.SameSite {
		case "Strict":
			hc.SameSite = http.SameSiteStrictMode
		case "Lax":
			hc.SameSite = http.SameSiteLaxMode
		case "None":
			hc.SameSite = http.SameSiteNoneMode
		}
		out = append(out, hc)
	}
	return out
}
