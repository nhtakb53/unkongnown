//go:build !windows

package browser

import "testing"

// Windows 밖에서는 버전 리소스를 읽지 않습니다.
//
// 이 스텁이 nil 오류를 돌려주면 DetectVersion이 빈 Version을 성공으로
// 보고 --version 경로로 넘어가지 않습니다.
func TestVersionFromBinaryIsNotUsedHere(t *testing.T) {
	v, err := versionFromBinary("/아무거나")
	if err == nil {
		t.Errorf("오류를 안 돌려줍니다 — DetectVersion이 빈 값을 믿게 됩니다: %+v", v)
	}
	if v.Full != "" || v.Major != 0 {
		t.Errorf("빈 값이 아닙니다: %+v", v)
	}
}
