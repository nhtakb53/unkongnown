package probe

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 계측 캡처는 파일로 저장되므로, 브라우저가 실어 보낸 자격증명이 그대로
// 남으면 안 됩니다. 실제로 초기 기준선에 개발 중이던 앱의 관리자 JWT가
// 통째로 저장되어 있었습니다.

func TestRedactCookieKeepsNamesDropsValues(t *testing.T) {
	in := http.Header{
		"Cookie": []string{"session=abc123; theme=dark; token=eyJhbGciOiJIUzI1NiJ9.xxx"},
	}
	got := redactHeaders(in)["Cookie"][0]

	// 이름과 개수는 지문이므로 남아야 합니다.
	for _, name := range []string{"session", "theme", "token"} {
		if !strings.Contains(got, name+"=") {
			t.Errorf("쿠키 이름 %q가 사라짐: %q", name, got)
		}
	}
	// 값은 하나도 남으면 안 됩니다.
	for _, secret := range []string{"abc123", "dark", "eyJhbGciOiJIUzI1NiJ9"} {
		if strings.Contains(got, secret) {
			t.Errorf("값 %q가 남아 있음: %q", secret, got)
		}
	}
	if n := strings.Count(got, redactedValue); n != 3 {
		t.Errorf("가려진 값이 %d개, want 3: %q", n, got)
	}
}

func TestRedactAuthorizationKeepsScheme(t *testing.T) {
	in := http.Header{
		"Authorization":       []string{"Bearer supersecrettoken"},
		"Proxy-Authorization": []string{"Basic dXNlcjpwYXNz"},
	}
	out := redactHeaders(in)

	if got := out["Authorization"][0]; got != "Bearer "+redactedValue {
		t.Errorf("Authorization = %q", got)
	}
	if got := out["Proxy-Authorization"][0]; strings.Contains(got, "dXNlcjpwYXNz") {
		t.Errorf("자격증명이 남아 있음: %q", got)
	}
}

func TestRedactLeavesOtherHeadersAlone(t *testing.T) {
	in := http.Header{
		"User-Agent":      []string{"Mozilla/5.0 …"},
		"Accept-Language": []string{"ko,en-US;q=0.9"},
		"Sec-Ch-Ua":       []string{`"Chromium";v="151"`},
	}
	out := redactHeaders(in)

	for name, want := range map[string]string{
		"User-Agent":      "Mozilla/5.0 …",
		"Accept-Language": "ko,en-US;q=0.9",
		"Sec-Ch-Ua":       `"Chromium";v="151"`,
	} {
		if got := out[name][0]; got != want {
			t.Errorf("%s = %q, want %q", name, got, want)
		}
	}
}

// TestRedactDoesNotMutateInput은 원본 헤더를 건드리지 않는지 확인합니다.
// 핸들러가 이후에 그 헤더를 쓸 수 있습니다.
func TestRedactDoesNotMutateInput(t *testing.T) {
	const raw = "session=keepme"
	in := http.Header{"Cookie": []string{raw}}

	_ = redactHeaders(in)

	if got := in.Get("Cookie"); got != raw {
		t.Errorf("원본이 바뀜: %q, want %q", got, raw)
	}
}

func TestRedactHandlesMalformedCookie(t *testing.T) {
	in := http.Header{"Cookie": []string{"novalue; =empty; ; a=b"}}
	got := redactHeaders(in)["Cookie"][0]

	if strings.Contains(got, "empty") || strings.Contains(got, "b") {
		t.Errorf("값이 남아 있음: %q", got)
	}
}

// TestCommittedCapturesHaveNoSecrets는 저장소에 커밋된 캡처 파일에
// 자격증명이 없는지 확인합니다.
//
// 계측 코드를 고쳐도 이미 저장된 파일은 그대로이므로, 파일 자체를 봅니다.
func TestCommittedCapturesHaveNoSecrets(t *testing.T) {
	root := filepath.Join("..", "..", "testdata")

	err := filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil || d.IsDir() || !strings.HasSuffix(path, ".json") {
			return err
		}

		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}

		// JWT는 어디에 있든 걸러냅니다.
		if strings.Contains(string(b), "eyJhbGciOi") {
			t.Errorf("%s 에 JWT로 보이는 값이 있습니다", path)
		}

		var c Capture
		if err := json.Unmarshal(b, &c); err != nil || c.HTTP == nil {
			return nil // 캡처 파일이 아니면 넘어갑니다.
		}
		for name, values := range c.HTTP.Headers {
			if !sensitiveHeaders[name] {
				continue
			}
			for _, v := range values {
				if !strings.Contains(v, redactedValue) {
					t.Errorf("%s 의 %s 헤더가 가려지지 않음: %q", path, name, v)
				}
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("testdata 순회: %v", err)
	}
}
