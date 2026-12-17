package golden

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
)

// 어느 플랫폼의 Chrome 골든을 쓸 것인가.
//
// # 왜 플랫폼마다 따로 두는가
//
// 4층(화면·GPU·글꼴·장치)은 운영체제마다 다릅니다. macOS에서 뜬 기준선을
// Windows 캡처와 견주면 그 차이가 전부 불일치로 잡히고, 그 속에서
// 자동화 흔적을 골라내야 합니다. 잡음이 많을수록 신호를 놓칩니다.
//
// # 없으면 어떻게 하는가
//
// 남의 플랫폼 것으로 물러섭니다. 없다고 비교를 건너뛰면 그 플랫폼에서는
// 아무것도 검증되지 않는데, 그게 제일 나쁩니다.
//
// 다만 물러섰다는 사실은 반드시 알립니다. 조용히 물러서면 "이 플랫폼
// 기준선이 있다"와 "없어서 남의 것을 쓴다"가 같아 보이고, 그러면
// 0층·2층·3층이 플랫폼을 안 탄다는 사실에 기대고 있다는 걸 아무도
// 모르게 됩니다. 실측으로는 안 탑니다 — Windows와 macOS의 JA4와 h2
// 지문이 같았습니다 — 하지만 그건 확인된 사실이지 보장이 아닙니다.

// chromeGoldenFallback은 이 플랫폼 것이 없을 때 쓸 골든입니다.
//
// macOS 것을 씁니다. 이 저장소에서 가장 먼저, 가장 오래 쓰인 기준선이라
// 가장 많이 검증됐습니다.
const chromeGoldenFallback = "chrome-154-darwin.json"

// ChromeName은 주어진 운영체제의 Chrome 골든 파일 이름입니다.
func ChromeName(goos string) string {
	return "chrome-154-" + goos + ".json"
}

// ChromePath는 지금 도는 운영체제의 Chrome 골든 경로입니다.
//
// ownOS가 거짓이면 이 플랫폼 기준선이 없어 다른 것으로 물러선 것입니다.
// 호출자는 그 사실을 남겨야 합니다.
func ChromePath() (path string, ownOS bool, err error) {
	dir, err := Dir()
	if err != nil {
		return "", false, err
	}
	return chromePathFor(runtime.GOOS, dir)
}

// chromePathFor는 운영체제와 디렉터리를 받아 고릅니다.
//
// runtime.GOOS는 컴파일 시점에 정해져서 시험에서 바꿀 수 없습니다.
// 물러서기가 제대로 도는지 재려면 인자로 받아야 합니다.
func chromePathFor(goos, dir string) (path string, ownOS bool, err error) {
	own := filepath.Join(dir, ChromeName(goos))
	if _, err := os.Stat(own); err == nil {
		return own, true, nil
	}

	back := filepath.Join(dir, chromeGoldenFallback)
	if _, err := os.Stat(back); err != nil {
		return "", false, fmt.Errorf("golden: %s도 %s도 없습니다: %w",
			ChromeName(goos), chromeGoldenFallback, err)
	}
	return back, false, nil
}
