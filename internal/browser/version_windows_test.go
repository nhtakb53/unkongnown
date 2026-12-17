package browser

import (
	"context"
	"strings"
	"testing"
)

// Windows에서 실행 파일의 버전 리소스를 읽는지 봅니다.
//
// # 이 시험은 CI에서 안 돕니다
//
// CI는 리눅스에서 돕니다. 그래서 이 파일은 실제 Windows 기계에서
// 교차 컴파일한 시험 바이너리로 돌려 확인했습니다.
//
//	GOOS=windows go test -c -o browser.test.exe ./internal/browser
//
// 안 도는 시험을 두는 이유는, 다음에 Windows에서 돌릴 때 무엇을
// 확인해야 하는지가 코드로 남아 있어야 하기 때문입니다.

func TestVersionFromBinaryReadsChrome(t *testing.T) {
	exe, err := FindExecutable()
	if err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	v, err := versionFromBinary(exe)
	if err != nil {
		t.Fatalf("버전 리소스를 못 읽었습니다: %v", err)
	}

	if v.Major == 0 {
		t.Errorf("major가 0입니다: %+v", v)
	}
	if strings.Count(v.Full, ".") != 3 {
		t.Errorf("네 자리가 아닙니다: %q", v.Full)
	}
	// UA에는 major만 실리므로, 여기서까지 뒤가 0이면 읽은 의미가 없습니다.
	if strings.HasSuffix(v.Full, ".0.0.0") {
		t.Errorf("UA처럼 뭉개진 값입니다: %q — 리소스가 아니라 다른 데서 왔을 수 있습니다", v.Full)
	}
	if v.Product == "" {
		t.Errorf("제품 이름이 비었습니다: %+v", v)
	}
	t.Logf("읽은 버전: %s", v)
}

func TestDetectVersionWorksOnWindows(t *testing.T) {
	// --version은 Windows에서 아무것도 답하지 않습니다. DetectVersion이
	// 그 길만 알고 있으면 여기서 실패합니다 — 실제로 실패했습니다.
	if _, err := FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	v, err := DetectVersion(context.Background(), "")
	if err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	if v.Major == 0 {
		t.Errorf("major가 0입니다: %+v", v)
	}
}
