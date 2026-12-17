package browser

import (
	"context"
	"testing"
)

func TestParseVersion(t *testing.T) {
	tests := []struct {
		in      string
		full    string
		major   int
		product string
	}{
		{"Google Chrome 151.0.7922.138 \n", "151.0.7922.138", 151, "Google Chrome"},
		{"Google Chrome 151.0.7922.138", "151.0.7922.138", 151, "Google Chrome"},
		{"Chromium 138.0.7204.100", "138.0.7204.100", 138, "Chromium"},
		{"Google Chrome 152.0.1.2 unknown", "152.0.1.2", 152, "Google Chrome"},
		// 제품 이름이 없어도 버전만 있으면 읽습니다.
		{"151.0.7922.138", "151.0.7922.138", 151, ""},
	}
	for _, tt := range tests {
		got, err := ParseVersion(tt.in)
		if err != nil {
			t.Errorf("ParseVersion(%q): %v", tt.in, err)
			continue
		}
		if got.Full != tt.full || got.Major != tt.major || got.Product != tt.product {
			t.Errorf("ParseVersion(%q) = %+v, want %s/%d/%s",
				tt.in, got, tt.full, tt.major, tt.product)
		}
	}
}

// TestParseVersionRejectsGarbage는 못 읽었을 때 조용히 0을 돌려주지
// 않는지 봅니다. 0이 기록되면 나중에 비교가 늘 통과합니다.
func TestParseVersionRejectsGarbage(t *testing.T) {
	for _, bad := range []string{"", "   ", "Google Chrome", "이상한 출력", "Chrome v", "0.1.2"} {
		if v, err := ParseVersion(bad); err == nil {
			t.Errorf("ParseVersion(%q)가 통과함: %+v", bad, v)
		}
	}
}

// TestParseVersionIgnoresNumbersInProductName은 제품 이름의 숫자를
// 버전으로 오인하지 않는지 봅니다.
func TestParseVersionIgnoresNumbersInProductName(t *testing.T) {
	got, err := ParseVersion("Chrome 2 Beta 151.0.7922.138")
	if err != nil {
		t.Fatalf("ParseVersion: %v", err)
	}
	if got.Major != 151 {
		t.Errorf("major = %d, want 151 (제품 이름의 2를 집으면 안 됩니다)", got.Major)
	}
}

func TestVersionString(t *testing.T) {
	if got := (Version{}).String(); got != "(알 수 없음)" {
		t.Errorf("빈 버전 = %q", got)
	}
	v := Version{Full: "151.0.1.2", Major: 151, Product: "Google Chrome"}
	if got := v.String(); got != "Google Chrome 151.0.1.2" {
		t.Errorf("String() = %q", got)
	}
}

// TestDetectVersionOnRealChrome은 실제 바이너리에 물어봅니다.
func TestDetectVersionOnRealChrome(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 실행하므로 -short에서는 건너뜁니다")
	}
	if _, err := FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	v, err := DetectVersion(context.Background(), "")
	if err != nil {
		t.Fatalf("DetectVersion: %v", err)
	}
	t.Logf("설치된 브라우저: %s", v)

	if v.Major < 100 {
		t.Errorf("major = %d — 파싱이 잘못된 것으로 보입니다", v.Major)
	}
	// UA는 major만 싣고 나머지를 0으로 뭉갭니다. 여기서는 전체가
	// 나와야 합니다.
	if v.Full == "" || v.Full == "0.0.0.0" {
		t.Errorf("전체 버전 = %q", v.Full)
	}
}

func TestDetectVersionFailsOnMissingBinary(t *testing.T) {
	if _, err := DetectVersion(context.Background(), "/없는/경로/chrome"); err == nil {
		t.Error("없는 실행 파일인데 오류가 없음")
	}
}
