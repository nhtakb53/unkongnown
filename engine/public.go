package engine

import (
	"context"

	"github.com/nhtakb53/unkongnown/internal/browser"
)

// 이 파일은 브라우저를 다루는 데 필요한 것을 밖으로 내줍니다.
//
// browser 패키지 자체는 안에 둡니다. 프로세스 기동과 프로필 관리는
// 엔진이 알아서 할 일이고, 밖에서 볼 필요가 있는 것은 몇 개뿐입니다.
// 공개 표면은 좁을수록 좋습니다 — 한 번 내주면 되돌리기 어렵습니다.

// ErrNoBrowser는 Chrome을 찾지 못했을 때입니다.
//
//	if errors.Is(err, engine.ErrNoBrowser) { ... }
var ErrNoBrowser = browser.ErrNotFound

// FindBrowser는 쓸 Chrome의 경로를 돌려줍니다.
//
// 없으면 ErrNoBrowser입니다. 테스트에서 건너뛸지 판단하거나, 어떤
// 바이너리가 쓰일지 미리 확인할 때 씁니다.
//
// UNKONGNOWN_CHROME 환경변수가 있으면 그것을 씁니다.
func FindBrowser() (string, error) { return browser.FindExecutable() }

// BrowserVersion은 설치된 Chrome의 버전입니다.
//
// exe가 비어 있으면 FindBrowser로 찾습니다.
func BrowserVersion(ctx context.Context, exe string) (Version, error) {
	return browser.DetectVersion(ctx, exe)
}

// Version은 브라우저 버전입니다.
//
// UA에는 major만 실리고 나머지가 0으로 뭉개지므로("Chrome/151.0.0.0"),
// 어느 빌드인지 알려면 바이너리에 물어봐야 합니다.
type Version = browser.Version

// ProfilePath는 이름 붙은 지속 프로필의 경로를 돌려주고 없으면 만듭니다.
//
// Options.ProfileName을 쓰면 엔진이 알아서 부르므로 보통은 필요 없습니다.
// 경로를 직접 알아야 할 때만 씁니다.
func ProfilePath(name string) (string, error) { return browser.ProfilePath(name) }

// ForgetProfile은 이름 붙은 프로필을 지웁니다.
// 쌓인 흔적을 버리고 처음부터 다시 시작할 때 씁니다.
func ForgetProfile(name string) error { return browser.ForgetProfile(name) }
