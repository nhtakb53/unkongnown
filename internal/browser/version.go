package browser

import (
	"context"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"time"
)

// 브라우저 버전 확인.
//
// # 왜 필요한가
//
// 골든은 특정 Chrome 버전에서 뜬 것입니다. Chrome이 올라가면 TLS 확장이
// 늘거나 HTTP/2 설정이 바뀌어 지문이 달라집니다 — 실제로 Chrome 151은
// 151 이전에 없던 ML-DSA 서명 알고리즘을 보냅니다.
//
// 그런데 지금은 그것을 알아챌 방법이 없습니다. Chrome이 조용히 올라간
// 뒤에도 낡은 골든과 계속 비교하게 되고, 차이가 나면 "우리가 틀렸나"를
// 먼저 의심하게 됩니다. 기준선이 낡은 것이 원인인데도 그렇습니다.
//
// # 왜 UA로는 안 되는가
//
// Chrome은 UA에 major 버전만 싣고 나머지는 0으로 뭉갭니다.
//
//	UA        Chrome/151.0.0.0
//	바이너리   151.0.7922.138
//
// 어느 빌드에서 뜬 골든인지는 바이너리에 물어봐야 압니다.

// Version은 Chrome 바이너리의 전체 버전 문자열입니다.
type Version struct {
	// Full은 "151.0.7922.138"처럼 네 자리 전부입니다.
	Full string `json:"full"`
	// Major는 151입니다. 지문이 바뀌는 단위는 보통 이쪽입니다.
	Major int `json:"major"`
	// Product는 "Google Chrome" 또는 "Chromium"입니다.
	Product string `json:"product"`
}

func (v Version) String() string {
	if v.Full == "" {
		return "(알 수 없음)"
	}
	if v.Product == "" {
		return v.Full
	}
	return v.Product + " " + v.Full
}

// DetectVersion은 실행 파일에 버전을 물어봅니다.
//
// exe가 비어 있으면 설치된 Chrome을 찾습니다.
func DetectVersion(ctx context.Context, exe string) (Version, error) {
	if exe == "" {
		found, err := FindExecutable()
		if err != nil {
			return Version{}, err
		}
		exe = found
	}

	// 실행 파일이 스스로 버전을 들고 있으면 그쪽이 먼저입니다.
	//
	// Windows의 Chrome은 GUI 앱이라 --version에 아무것도 답하지
	// 않습니다(실측: 출력도 종료 코드도 없음). 그쪽은 파일의 버전
	// 리소스를 읽습니다. 다른 운영체제에서는 이 호출이 곧바로 실패하고
	// 아래 --version으로 넘어갑니다.
	if v, err := versionFromBinary(exe); err == nil {
		return v, nil
	}

	// --version은 즉시 끝납니다. 오래 걸리면 무언가 잘못된 것이라
	// 기다리지 않습니다.
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()

	out, err := exec.CommandContext(ctx, exe, "--version").Output()
	if err != nil {
		return Version{}, fmt.Errorf("browser: 버전 확인: %w", err)
	}
	v, err := ParseVersion(string(out))
	if err != nil {
		return Version{}, fmt.Errorf("browser: %q: %w", strings.TrimSpace(string(out)), err)
	}
	return v, nil
}

// ParseVersion은 "--version" 출력을 뜯습니다.
//
//	Google Chrome 151.0.7922.138
//	Chromium 151.0.7922.138
//	Google Chrome 151.0.7922.138 unknown
func ParseVersion(s string) (Version, error) {
	fields := strings.Fields(strings.TrimSpace(s))
	if len(fields) == 0 {
		return Version{}, fmt.Errorf("빈 출력")
	}

	// 숫자로 시작하는 첫 낱말이 버전입니다. 제품 이름은 낱말 수가
	// 달라서("Google Chrome" 둘, "Chromium" 하나) 자리로 못 찾습니다.
	for i, f := range fields {
		major, ok := leadingNumber(f)
		if !ok {
			continue
		}
		return Version{
			Full:    f,
			Major:   major,
			Product: strings.Join(fields[:i], " "),
		}, nil
	}
	return Version{}, fmt.Errorf("버전 숫자를 찾지 못함")
}

// leadingNumber는 "151.0.7922.138"에서 151을 뽑습니다.
// 점이 없는 순수 숫자는 버전이 아니라고 봅니다 — 제품 이름에 섞인
// 숫자를 버전으로 오인하면 엉뚱한 값이 기록됩니다.
func leadingNumber(s string) (int, bool) {
	dot := strings.IndexByte(s, '.')
	if dot <= 0 {
		return 0, false
	}
	n, err := strconv.Atoi(s[:dot])
	if err != nil || n <= 0 {
		return 0, false
	}
	return n, true
}
