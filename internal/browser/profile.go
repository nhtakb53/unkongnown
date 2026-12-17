package browser

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// 프로필 지속성.
//
// # 왜 필요한가
//
// 기본 동작은 매번 새 임시 프로필을 만들고 끝나면 지웁니다. 재현성에는
// 좋지만, 그렇게 뜬 브라우저는 방문 기록도 저장소도 완전히 비어 있습니다.
// 실측하면 이렇게 보입니다.
//
//	history.length      2
//	localStorage        0개
//	indexedDB           0개
//	navigator.storage   사용량 0
//	권한 상태            전부 prompt
//
// 진짜 사람의 브라우저는 이렇지 않습니다. 매번 완전히 처음인 방문자는
// 그 자체로 눈에 띕니다.
//
// # 무엇이 남고 무엇이 안 남는가 (실측)
//
// 같은 프로필로 두 번 방문하면 localStorage와 IndexedDB는 남습니다.
// 세션 쿠키는 남지 않습니다 — 브라우저를 닫으면 지워지는 것이 정상이라
// 이것은 고칠 것이 아닙니다.

// ProfilePath는 이름 붙은 프로필의 경로를 돌려주고 없으면 만듭니다.
//
//	dir, _ := browser.ProfilePath("기본")
//	engine.Open(ctx, engine.Options{UserDataDir: dir})
//
// 같은 이름으로 다시 부르면 같은 경로가 나오므로, 방문 기록과 저장소가
// 실행 사이에 쌓입니다.
func ProfilePath(name string) (string, error) {
	safe := safeProfileName(name)
	if safe == "" {
		return "", fmt.Errorf("browser: 쓸 수 없는 프로필 이름: %q", name)
	}

	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "unkongnown", "profiles", safe)

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", fmt.Errorf("browser: 프로필 디렉터리 생성: %w", err)
	}
	return dir, nil
}

// safeProfileName은 이름을 디렉터리로 쓸 수 있게 다듬습니다.
//
// 경로 구분자와 상위 참조를 막습니다. 이름이 그대로 경로가 되므로
// "../../"이 들어오면 엉뚱한 곳을 건드리게 됩니다.
func safeProfileName(name string) string {
	name = strings.TrimSpace(name)
	if name == "" || name == "." || name == ".." {
		return ""
	}
	cleaned := strings.Map(func(r rune) rune {
		switch r {
		case '/', '\\', ':', '*', '?', '"', '<', '>', '|', 0:
			return '_'
		}
		return r
	}, name)

	// 점만으로 이루어진 이름은 상위 디렉터리를 가리킬 수 있습니다.
	if strings.Trim(cleaned, ".") == "" {
		return ""
	}
	return cleaned
}

// ForgetProfile은 이름 붙은 프로필을 지웁니다.
//
// 쌓인 흔적을 버리고 처음부터 다시 시작할 때 씁니다.
func ForgetProfile(name string) error {
	safe := safeProfileName(name)
	if safe == "" {
		return fmt.Errorf("browser: 쓸 수 없는 프로필 이름: %q", name)
	}
	base, err := os.UserCacheDir()
	if err != nil {
		base = os.TempDir()
	}
	dir := filepath.Join(base, "unkongnown", "profiles", safe)

	// 우리가 만드는 경로 아래인지 한 번 더 확인합니다. 지우는 일은
	// 되돌릴 수 없으므로 계산이 어긋났을 때 멈춰야 합니다.
	root := filepath.Join(base, "unkongnown", "profiles")
	if !strings.HasPrefix(dir, root+string(filepath.Separator)) {
		return fmt.Errorf("browser: 프로필 경로가 예상 밖입니다: %s", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return fmt.Errorf("browser: 프로필 삭제: %w", err)
	}
	return nil
}
