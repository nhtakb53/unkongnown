//go:build !windows

package browser

import "errors"

// errNoBinaryVersion은 이 운영체제에서는 실행 파일에 직접 물어보지
// 않는다는 뜻입니다. --version이 제대로 답하므로 그쪽을 씁니다.
var errNoBinaryVersion = errors.New("browser: 이 운영체제에서는 버전 리소스를 읽지 않습니다")

func versionFromBinary(string) (Version, error) { return Version{}, errNoBinaryVersion }
