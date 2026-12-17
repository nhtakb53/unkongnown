# unkongnown

[English](README.md)

> On the Internet, nobody knows you're a dog.
> (인터넷에서는 아무도 네가 개인 줄 모른다.)
>
> 피터 스타이너, 《뉴요커》, 1993

이름은 *unknown* 안에 *kong*을 숨긴 것입니다. 콩은 이 프로젝트의 주인공인 개, 달콩이입니다.

Go로 쓴 스텔스 브라우저 자동화 라이브러리입니다. 진짜 Chrome을 CDP로 몰거나
(Engine B), 브라우저 없이 Chrome 지문으로 요청합니다(Engine A).

스텔스 기능을 만들기 전에 **계측기를 먼저 만들었습니다.** 진짜 Chrome과 우리가 만든
것이 무엇이 다른지 측정할 수 없으면, 그 위에 쌓는 모든 것이 추측입니다. 무엇을
어떻게 쟀는지는 [NOTES.md](NOTES.md)에 있습니다.

```go
s, _ := engine.Open(ctx, engine.Options{Headless: true})
defer s.Close()

s.Navigate(ctx, "https://example.com")
s.Fill(ctx, "#email", "a@b.com")        // 실제 키 이벤트, 사람 리듬
s.Select(ctx, "#plan", "pro")
s.Check(ctx, "#agree")
s.ClickAndWait(ctx, "button[type=submit]")   // 이동까지 대기

n, _ := s.Count(ctx, ".result-row")
png, _ := s.Screenshot(ctx)
```

모든 조작은 요소가 실제로 조작 가능해질 때까지 자동으로 기다립니다.

**자동화를 드러내는 차이: 0개.** 0층(TLS·HTTP/2), 2층(자동화 흔적),
3층(CDP 프로토콜 지문)이 사람이 직접 연 Chrome과 완전히 일치합니다.
남은 것은 기기·환경 차이뿐입니다 ([NOTES.md](NOTES.md)의 "남은 격차").

```
 ┌─ 사람이 직접 연 진짜 Chrome ─┐        ┌─ unkongnown ─┐
 └──────────────┬──────────────┘        └──────┬──────┘
                └───────────┬──────────────────┘
                            ▼
                     프로브 서버 (계측)
                            │
                 golden.json ⟷ actual.json
                            ▼
                     diff → 할 일 목록
```

## 설치

```sh
go get github.com/nhtakb53/unkongnown
```

Chrome이 필요합니다. 찾는 순서는 표준 설치 경로이고,
`UNKONGNOWN_CHROME`으로 직접 지정할 수 있습니다.

## 무엇이 되고 무엇이 안 되나

| 용도 | 상태 |
|---|---|
| 자기 앱 E2E 테스트 자동화 | 됩니다. `unktest`로 `go test`에 붙고 실패하면 증거를 남깁니다 |
| 서비스·CLI에서 브라우저 몰기 | 됩니다. `engine`을 직접 임포트합니다 |
| 지문 계측 (0~4층 + 세션 축) | 됩니다. 사람이 직접 연 Chrome을 기준선으로 씁니다 |
| 브라우저 없이 Chrome 지문으로 요청 | 됩니다(`enginea`). h2·h1 둘 다 |
| **JS를 봐야 하는 곳에 Engine A** | 안 됩니다. 2~4층이 없으므로 Engine B를 쓰십시오 |
| **캡차 통과** | 안 합니다. 이 도구가 하는 일이 아닙니다 |
| **속도 제한 회피** | 안 됩니다. 횟수로 막는 곳은 지문과 무관합니다 |

치명 격차(자동화 노출)는 세 모드 모두 **0개**이고, bot.sannysoft은 탐지
0건, CreepJS는 **0% headless · 0% stealth**입니다.

## 사용 원칙

자기 서비스나 사용을 허락받은 대상에만 씁니다. 대상 사이트의 약관과
robots.txt를 지킵니다.

티켓·좌석 되팔기, 계정 대량 생성, 접근 제한이나 결제·인증 우회, 남의
서비스에 부담을 주는 대량 요청에는 쓰지 않습니다.

이 도구는 캡차를 풀지 않고 횟수 제한을 피하지 않습니다.

## 빠른 시작

```sh
make help        # 사용 가능한 명령
make test        # 테스트 (경합 검출 포함)
make check       # Go 기준선을 새로 뜨고 Chrome 골든과 비교
make selfcheck   # unkongnown 엔진으로 자기 자신을 측정해 골든과 비교
```

## 명령

```sh
unkongnown probe                          # 서버를 띄우고 접속마다 지문 표시
unkongnown capture -o FILE -open          # 기본 브라우저를 엶 (골든 기준선용)
unkongnown capture -o FILE -engine        # unkongnown 엔진으로 엶 (자기 측정)
unkongnown capture -o FILE -self          # Go 표준 클라이언트 (JS 없음)
unkongnown diff [-all] GOLDEN ACTUAL      # 두 캡처 비교 (불일치 시 종료 코드 1)
```

`-engine` 모드에 `-headful`, `-lang "ko,en-US,en"`을 함께 줄 수 있습니다.
Makefile 단축키도 있습니다.

```sh
make check       # Go 표준 클라이언트 기준선 → 골든과 비교
make selfcheck   # unkongnown 엔진으로 자기 측정 → 골든과 비교
```

### 기준선을 오염시키지 않기

계측 서버를 `localhost`로 띄우면 기준선이 오염됩니다. 실제로 두 가지 사고가
있었습니다.

**쿠키가 딸려옵니다.** 쿠키는 포트가 아니라 **호스트** 단위로 범위가
정해집니다. `localhost`에서 돌던 다른 애플리케이션의 세션 쿠키가
`localhost:8443`의 프로브로 그대로 전송됐고, 캡처 파일에 관리자 JWT가
통째로 저장됐습니다.

→ 프로브는 `wk-probe.localhost`를 씁니다. `*.localhost`는 RFC 6761에 따라
브라우저가 루프백으로 해석하면서도, 쿠키 관점에서는 별개의 호스트입니다.
그리고 `Cookie`·`Authorization` 값은 저장 시점에 지웁니다. 이름과 개수는
지문이므로 남기고 값만 `<redacted>`로 바꿉니다.

**인증서 경고가 헤더를 바꿉니다.** 실행할 때마다 새 인증서를 만들면 매번
경고가 뜨고, 통과할 때 재이동이 일어나 `Cache-Control: max-age=0`이 붙습니다.
그러면 기준선이 "새로고침한 요청"이 되어 평범한 이동과 비교할 수 없습니다.

→ 인증서를 `$XDG_CONFIG_HOME/unkongnown/probe-cert.pem`에 유지합니다.
브라우저가 예외를 기억해 경고가 한 번만 뜹니다.

### 골든 기준선 갱신

Chrome이 업데이트되면 기준선도 다시 떠야 합니다. **반드시 사람이 직접 연
브라우저여야 합니다.** 자동화된 브라우저로 뜨면 기준선 자체가 오염됩니다.

```sh
make golden LABEL="Chrome 159 수동 (골든)"
```

인증서 경고가 뜨면 `고급` → `계속 진행`을 누릅니다. 자체 서명 인증서를 쓰는
이유는, 측정 대상이 TLS 핸드셰이크 자체라 평문 HTTP로는 잴 것이 없기 때문입니다.

**첫 캡처는 버리고 한 번 더 뜨십시오.** 경고를 통과할 때 재이동이 일어나
`Cache-Control: max-age=0`이 붙습니다. 두 번째부터는 브라우저가 예외를
기억해 평범한 이동이 됩니다.

**Engine A의 확장 본문도 같이 다시 재십시오.** Chrome 152부터 보내는
Trust Anchor Identifiers 확장(`ca34`)의 본문은 루트 스토어를 따라 바뀌는데,
JA4는 확장 종류만 보므로 낡아도 골든 대조에 드러나지 않습니다. 재는 방법은
[NOTES.md](NOTES.md)의 "Engine A: 152의 확장 하나를 더 싣는다"에 있습니다.

### 플랫폼마다 따로 뜹니다

4층(화면·GPU·글꼴·장치)은 운영체제마다 다릅니다. 남의 플랫폼 기준선과
견주면 그 차이가 전부 불일치로 잡히고, 그 속에서 자동화 흔적을 골라내야
합니다.

```
testdata/golden/chrome-159-darwin.json
testdata/golden/chrome-151-windows.json   (아직 151이라 다시 뜨기 전까지는 안 쓰임)
```

`golden.ChromePath()`가 도는 운영체제 것을 고릅니다. 파일 이름에 Chrome
major가 들어가므로 골든을 새 major로 뜰 때는 `golden.ChromeName`·
`chromeGoldenFallback`·Makefile의 `GOLDEN` 세 곳도 같이 올립니다. 없으면
macOS 것으로 물러서되 **물러섰다는 사실을 함께 돌려줍니다.** 조용히 물러서면 "이
플랫폼에서 검증됐다"와 "남의 기준선과 견줬을 뿐"이 같아 보입니다.

실측으로는 0층·1층이 플랫폼을 안 탑니다(macOS와 Windows의 JA4·h2·헤더
순서가 같았습니다). 그래서 물러서도 대개 맞습니다. 다만 그건 확인된
사실이지 보장이 아닙니다. [NOTES.md](NOTES.md)의 "플랫폼별 기준선" 참조.

## 구동 엔진 (Engine B)

`engine`은 실제 Chrome을 CDP로 직접 몹니다. 핵심 불변식은 하나입니다.
**`Runtime.enable`을 절대 호출하지 않는다.** 주석이 아니라 연결 수준에서
금지합니다(`cdp.Conn.Forbid`). 어떤 코드 경로도 부를 수 없습니다.

JS 실행은 격리 세계 + `Runtime.evaluate`로 합니다. 격리 세계는 페이지와 DOM은
공유하지만 JS 전역은 공유하지 않으므로, 우리가 만든 변수가 페이지에서 보이지
않습니다. Playwright가 `__pwInitScripts`를 노출하는 것이 이 격리를 쓰지 않아
생기는 문제입니다.

### auto-wait

`Click`은 요소가 조작 가능해질 때까지 다섯 가지를 확인하며 기다립니다.

| 조건 | 확인 방법 |
|---|---|
| 존재 | `querySelector`가 찾는가 |
| 표시 | `display`/`visibility`와 크기가 유효한가 |
| 활성 | `disabled`/`aria-disabled`가 아닌가 |
| 안정 | 두 프레임에 걸쳐 위치가 그대로인가 (애니메이션 배제) |
| 도달 | `elementFromPoint`가 대상이나 그 자손을 돌려주는가 (가림 배제) |

실패하면 `NotActionableError`가 마지막 상태를 담습니다. "요소 없음"과
"모달에 가려짐"은 고칠 곳이 다릅니다.

입력은 `Input.dispatchMouseEvent` / `dispatchKeyEvent`로 보냅니다.
JS의 `el.click()`은 `isTrusted: false`라 쓰지 않습니다.

### API

| 이동·읽기 | 조작 | 상태 |
|---|---|---|
| `Navigate` `URL` `Title` | `Click` `ClickAt` `ClickAndWait` | `Count` `Texts` |
| `Text` `Value` `Attribute` | `Fill` `Type` `Press` | `IsVisible` `IsEnabled` `IsChecked` |
| `Eval` `Call` | `Select` `Check` `Uncheck` | `WaitFor` `WaitReady` |
| `Screenshot` `Frame` | `Hover` `MoveTo` `Upload` `Think` | |
| `Pages` `NewPage` `ExpectPopup` | `Activate` `WaitForLoad` | `WaitForText` |
| `Route` `Unroute` | `Upload` `SetDownloadDir` | `ExpectDownload` `WaitForFile` |

### 다운로드

```go
s.SetDownloadDir(ctx, "out/")
dl, _ := s.ExpectDownload(ctx, func() error {
    return s.Click(ctx, "a.export")
})
data, _ := dl.Bytes()
```

Chrome은 GUID가 아니라 **제안된 파일 이름**으로 저장합니다. 다만 같은
이름이 이미 있으면 `report (1).csv`처럼 번호를 붙이므로 이름만 믿을 수
없습니다. 제안 이름 → GUID → 가장 최근 파일 순으로 찾고, 받는 중인
`.crdownload`는 제외합니다.

### 네트워크 가로채기

```go
// 광고·추적기를 잘라 테스트를 빠르게
s.Route(ctx, "*/ads/*", func(r *engine.Route) error { return r.Abort("") })

// 백엔드 없이 응답을 지어내기
s.Route(ctx, "*/api/me", func(r *engine.Route) error {
    return r.Fulfill(200, "application/json", []byte(`{"id":1}`))
})

// 어떤 요청이 나갔는지 관측만
s.Route(ctx, "*/api/*", func(r *engine.Route) error {
    log.Println(r.Request.Method, r.Request.URL)
    return r.Continue()
})
```

**`Fetch.enable`은 조건에 맞는 모든 요청을 멈춰 세웁니다.** 처리 루프가
돌지 않으면 페이지 이동조차 반환되지 않습니다. 실측에서 90초 만에
타임아웃했습니다.

그래서 이 구현의 계약은 하나입니다. **어떤 요청도 멈춘 채 남기지 않는다.**

- 어디에도 안 맞는 요청 → 통과
- 핸들러가 오류를 반환 → 통과
- 핸들러가 아무 결정도 안 함 → 통과

`TestRouteHandlerErrorDoesNotStall`과 `TestRouteDoesNotStallPage`가 이 계약을
지킵니다. 페이지가 굳는 것이 가로채기에서 나올 수 있는 최악의 결과입니다.

### 새 탭과 팝업

SSO 로그인이나 결제는 새 창으로 뜨는 일이 흔합니다.

```go
popup, _ := s.ExpectPopup(ctx, func() error {
    return s.Click(ctx, "button.sso-login")
})
defer popup.Close()          // 그 탭만 닫습니다
popup.WaitForLoad(ctx)
popup.Fill(ctx, "#id", "…")
```

구독을 클릭 *이전에* 겁니다. 창은 클릭 직후 열리므로 클릭하고 나서
구독하면 이미 지나간 사건을 기다리게 됩니다.

`Target.setAutoAttach`를 페이지 세션에 걸면 그 페이지의 하위 타깃(워커 등)만
잡습니다. 새 탭은 브라우저 수준 사건이라 `Target.setDiscoverTargets`로
브라우저 세션에서 지켜봐야 합니다.

`WaitForLoad`는 이벤트가 아니라 상태를 되묻습니다. 팝업에 붙는 시점에는
로드 이벤트가 이미 지나갔을 수 있어서, 기다리면 그대로 멈춥니다.
`about:blank`는 아직 로드되지 않은 것으로 봅니다. 팝업은 빈 문서로 열린
뒤 실제 주소로 이동하기 때문입니다.

### 세션 종류와 Close

`Close`가 무엇을 닫는지는 세션 종류에 달려 있습니다. 이걸 구분하지 않으면
팝업 하나 닫을 때 브라우저 전체가 죽습니다.

| 종류 | Close가 하는 일 |
|---|---|
| 최초 세션 | 연결과 브라우저를 모두 종료 |
| 팝업·새 탭 (`ExpectPopup` `NewPage`) | 그 탭만 닫음 |
| 프레임 (`Frame`) | 탭을 공유하므로 아무것도 안 함 |

### iframe

`Frame`은 그 프레임에 묶인 **파생 세션**을 돌려줍니다. 같은 API가 그대로
동작합니다.

```go
f, _ := s.Frame(ctx, "iframe#payment")
f.Fill(ctx, "#card", "4242424242424242")
f.Click(ctx, "button.pay")
```

두 가지를 처리합니다.

- **격리 세계가 프레임마다 따로**: 최상위 컨텍스트로는 자식 프레임의
  DOM에 닿지 못합니다.
- **좌표계 변환**: 프레임 안에서 잰 좌표는 그 프레임 기준인데 마우스
  이벤트는 페이지 전체 좌표를 받습니다. iframe의 테두리·패딩까지 더해야
  콘텐츠 원점이 맞습니다.

조작 직전마다 위치를 다시 재고, 그 과정에서 iframe을 화면 안으로
끌어옵니다. 프레임 안의 조작 가능성 검사는 프레임 자신의 뷰포트만 보므로,
"프레임 안에서는 버튼이 보이는데 iframe 자체가 화면 밖"인 상황을 스스로
알아채지 못하기 때문입니다.

`Select`만 예외적으로 JS로 동작합니다. 네이티브 드롭다운은 OS가 그리는
창이라 CDP 입력 이벤트가 닿지 않기 때문이며, 따라서 이때 발생하는
`change` 이벤트는 `isTrusted: false`입니다. 다른 자동화 도구도 같은
한계를 갖습니다.

### 기본 스텔스 플래그

`--disable-blink-features=AutomationControlled` 하나만 붙입니다.
플래그 조합 자체가 지문이므로 최소로 유지합니다.

CDP를 붙이면 Chrome이 `navigator.webdriver`를 참으로 보고합니다.
**헤드리스 여부와 무관하며 CDP 부착 자체가 원인**입니다(실측). 이 플래그는
그 동작을 Blink 레벨에서 끕니다. JS로 덮어쓰는 흔한 방법은 속성 서술자가
`js-getter`로 바뀌어 오히려 탐지되지만, 이 플래그는 `native-getter`를
유지합니다.

`NoStealthArgs: true`로 끄면 대조 실험을 할 수 있고, 실제로 테스트가
그렇게 대조를 겁니다.

## 골든이 낡았는지 알아채기

골든은 특정 Chrome 버전의 지문입니다. Chrome이 올라가면 지문이 달라집니다.
Chrome 151은 이전에 없던 ML-DSA 서명 알고리즘을 보냅니다.

Chrome은 **조용히 자동 업데이트됩니다.** 그러면 낡은 골든과 계속 비교하게
되고, 차이가 나면 "우리 엔진이 틀렸나"를 먼저 의심하게 됩니다. 기준선이
낡은 것이 원인인데도 그렇습니다.

```
$ go test ./engine -run TestGoldenIsNotStale
--- FAIL: TestGoldenIsNotStale
    골든이 낡았습니다.

      골든    Chrome 150
      설치됨  Google Chrome 151.0.7922.138

    make golden      사람이 직접 브라우저에서 다시 뜹니다 (수동)
    make selfcheck   엔진으로 다시 뜬 뒤 비교합니다
```

**UA로는 안 됩니다.** Chrome은 UA에 major만 싣고 나머지를 0으로 뭉갭니다.

```
UA        Chrome/151.0.0.0
바이너리   151.0.7922.138
```

어느 빌드에서 뜬 골든인지는 바이너리에 물어봐야 알 수 있어서, 캡처할 때
전체 버전을 함께 남깁니다. 예전에 뜬 골든에는 그 필드가 없으므로 UA에서
major만 뽑아 물러섭니다.

**major만 봅니다.** Chrome은 몇 주에 한 번 패치를 내는데 그때마다 다시
뜨라고 하면 아무도 안 지킵니다. 지문이 실제로 움직이는 단위는 major입니다.

골든끼리 버전이 어긋나는 것도 함께 봅니다. 기준선과 엔진 캡처가 서로 다른
Chrome에서 나오면, 둘을 비교해 나온 차이를 엔진 탓으로 볼 수 없습니다.

### diff에도 나옵니다

시험은 CI가 봅니다. 그런데 `unkongnown diff`를 손으로 돌릴 때는 시험이 안
돕니다. 버전 때문에 생긴 차이가 엔진 때문에 생긴 차이와 **똑같은 모양으로
섞여** 나오고, 그것을 모르고 보면 멀쩡한 엔진을 뜯게 됩니다.

그래서 diff가 먼저 말합니다.

```
$ unkongnown diff testdata/golden/chrome-152-darwin.json new.json

  golden  Chrome 151 수동 (골든)
  actual  unkongnown Engine B

  ⚠ 골든이 낡았습니다. Chrome 151에서 뜬 기준선을 Chrome 152와 견주고 있습니다.
    아래 차이 중 일부는 엔진이 아니라 버전 때문입니다.
    make golden 으로 기준선을 다시 뜨십시오.

  ✗ http.user_agent
      ...

  9개 불일치 / 94개 검사 (※ 1개는 견줄 수 없어 세지 않음)
  ⚠ 기준선은 Chrome 151, 지금은 152입니다. 위 차이에 버전 몫이 섞여 있습니다.
```

**차이 목록보다 먼저 나와야 합니다.** 뒤에 붙이면 이미 스무 줄을 훑으며
틀린 가설을 세운 뒤입니다. `-all`로 돌리면 위쪽이 화면 밖으로 밀려나므로
판정 옆에 한 번 더 답니다.

**모를 때는 침묵합니다.** Go 표준 클라이언트나 Engine A에는 브라우저
버전이라는 것이 아예 없습니다. 그것까지 낡음으로 보면 정상 비교마다
경고가 뜨고, 늘 뜨는 경고는 아무도 안 읽습니다.

## 밖에서 쓰기

```
github.com/nhtakb53/unkongnown/engine    브라우저를 몹니다 (Engine B)
github.com/nhtakb53/unkongnown/enginea   브라우저 없이 요청합니다 (Engine A)
github.com/nhtakb53/unkongnown/cdp       CDP 직접 호출 (탈출구)
github.com/nhtakb53/unkongnown/unktest    go test 연동
```

계측 하네스(probe·ja4·h2fp·golden·behavior·session)는 안에 둡니다. CLI가
쓰는 것이지 남이 쓸 것이 아닙니다.

### 서비스·CLI에서

```go
exe, err := engine.FindBrowser()
if errors.Is(err, engine.ErrNoBrowser) { ... }

s, err := engine.Open(ctx, engine.Options{
    Headless:    true,
    ProfileName: "기본",   // 흔적이 실행 사이에 쌓입니다
})
defer s.Close()

s.Navigate(ctx, "https://example.com/")
s.Glance(ctx)                 // 이미 정한 것을 누르기 전
s.Click(ctx, "#next")
```

### 탈출구

엔진이 안 해주는 것은 CDP를 직접 부릅니다.

```go
var conn *cdp.Conn = s.Conn()
conn.Call(ctx, s.SessionID(), "Emulation.setGeolocationOverride", params, nil)
```

`Runtime.enable`과 `Console.enable`은 막혀 있습니다. 그 둘이 3층 지문을
켜기 때문입니다. 부르면 오류가 납니다.

### 지켜지는 것

`api_test.go`가 세 가지를 지킵니다.

- **공개 API가 내부 타입을 드러내지 않습니다.** 새면 밖에서 이름을 적을
  수 없어 변수에 담거나 함수로 넘기지 못합니다. 반쪽 API가 됩니다.
- **엔진을 여는 데 필요한 것이 전부 공개입니다.** 한동안 전부 internal
  아래 있어서 빌드도 테스트도 통과하는데 밖에서는 브라우저 하나 못
  띄우는 상태였습니다. 아무 검사도 그것을 알려주지 않았습니다.
- **계측 도구가 실수로 공개되지 않습니다.** 공개 표면은 한 번 내주면
  되돌리기 어렵습니다.

## go test에서 쓰기 (unktest)

브라우저 테스트가 실패하면 셀렉터 이름과 타임아웃만 남습니다. 그때 화면에
무엇이 있었는지는 브라우저와 함께 사라집니다. `unktest`는 **실패한 테스트에
한해** 화면 사진·페이지 HTML·요약을 남깁니다.

```go
import "github.com/nhtakb53/unkongnown/unktest"

func TestLogin(t *testing.T) {
    s := unktest.New(t, unktest.Options{})
    ctx := s.Context()

    s.Navigate(ctx, "https://example.com/login")
    s.Fill(ctx, "#id", "user")
    s.Click(ctx, "button[type=submit]")

    s.Logf("로그인 제출함")           // 실패하면 summary.txt에 함께 남습니다
    if err := s.WaitFor(ctx, ".dashboard"); err != nil {
        t.Fatalf("대시보드가 안 뜸: %v", err)
    }
}
```

브라우저 종료와 증거 저장은 `t.Cleanup`이 알아서 합니다. Chrome이 없거나
`-short`면 건너뜁니다. 실패하면 이렇게 남습니다.

```
testdata/artifacts/TestLogin/
  screen.png     그때의 화면
  page.html      그때의 DOM
  summary.txt    주소·제목·네트워크 오류·Logf 기록
```

`UNKONGNOWN_ARTIFACTS`나 `Options.ArtifactDir`로 위치를 옮길 수 있습니다.

### 페이지 오류를 어디까지 볼 수 있는가 (실측)

| 방법 | JS 오류 | 네트워크 오류 | 3층 | 페이지에 보임 |
|---|---|---|---|---|
| 격리 세계 리스너 | **0건** | - | 안전 | 안 보임 |
| `Log.enable` | 0건 | **잡힘** | 안전 | 안 보임 |
| 메인 세계 주입 | **잡힘** | - | 안전 | **보임** |

격리 세계에 `addEventListener("error")`를 걸어도 메인 세계의 uncaught
오류는 **한 건도** 오지 않습니다. `Runtime.enable`은 3층에 걸려 금지고,
`Console.enable`도 Runtime을 암묵적으로 켜므로 금지입니다. 남은 통로인
Log 도메인은 네트워크 오류만 배달합니다. `console.error`도, 던져진
예외도 오지 않습니다.

JS 오류까지 보려면 메인 세계에 주입해야 하고, 그러면 페이지가 우리를
봅니다. `Object.keys`에는 안 걸리지만 `"__wkErrors" in globalThis`는
참입니다. 3층이 아니라 2층 신호입니다.

그래서 **네트워크 오류는 기본, JS 오류는 옵트인**입니다.

```go
s := unktest.New(t, unktest.Options{CaptureJSErrors: true})  // 대가를 알고 켜기
```

### 프로필 지속성

기본 동작은 매번 새 임시 프로필을 만들고 끝나면 지웁니다. 재현성에는
좋지만, 그렇게 뜬 브라우저는 **완전히 비어 있습니다**.

```
history.length      2
localStorage        0개
indexedDB           0개
권한 상태            전부 prompt
```

진짜 사람의 브라우저는 이렇지 않습니다. 매번 처음인 방문자는 그 자체로
눈에 띕니다. 이름 붙은 프로필을 쓰면 흔적이 실행 사이에 쌓입니다.

```sh
unkongnown capture -engine -profile 기본 -o out.json
```

```go
engine.Open(ctx, engine.Options{ProfileName: "기본"})
```

실측하면 2회차에 `localStorage 1개`, `indexedDB 1개`가 남아 있습니다.
세션 쿠키는 남지 않는데, 브라우저를 닫으면 지워지는 것이 정상이라 고칠
것이 아닙니다.

**프로필을 다시 써도 지문은 그대로입니다.** 같은 프로필로 두 번 캡처해
비교하면 95개 검사 중 `navigator.connection`(RTT 실측값, 잡음)만
움직입니다.

#### 재사용이 왜 안 됐는가

처음에는 같은 프로필로 두 번 뜨면 `connection refused`로 죽었습니다.

Chrome은 CDP 엔드포인트를 `DevToolsActivePort` 파일에 적습니다. 우리
런처는 그 파일을 기다렸다가 읽는데, **지난 실행의 파일이 남아 있으면
그것을 즉시 읽고** 이미 죽은 포트를 돌려줬습니다. Chrome이 새 포트를
쓰기 전에 반환된 것입니다.

기동 전에 지워서 고쳤습니다. Chrome이 준비되면 새로 씁니다.

### CI 리포트

CI 대시보드는 JUnit XML만 읽습니다. `go test`의 사람용 출력은 못 읽어서
실패해도 "빌드 실패" 한 줄로만 보입니다.

```sh
make ci        # 테스트 → report.xml, go test의 종료 코드는 보존
```

직접 부를 수도 있습니다.

```sh
go test -json ./... > out.json
unkongnown junit -i out.json -o report.xml -artifacts testdata/artifacts
```

`-artifacts`를 주면 실패 메시지에 증거 디렉터리 경로가 붙어 CI에서 바로
찾아갈 수 있습니다.

종료 코드로 실패를 알리지 **않습니다**. 파이프에서는 `go test`의 종료
코드가 이미 사라진 뒤라, 여기서 1을 내면 "변환 실패"와 "테스트 실패"가
섞입니다. 빌드를 빨갛게 만드는 건 `go test`의 몫입니다.

변환기가 조용히 삼키지 않는 것들:

- **빌드 오류**: 테스트가 하나도 안 돈 채 패키지만 실패하면 순진한 변환기는
  "0건 통과"를 냅니다. CI는 초록불을 켜고 아무도 모릅니다. 자리를 만들어 남깁니다.
- **결과가 안 온 테스트**: 패닉이나 타임아웃으로 러너가 죽으면 마지막
  테스트에 pass/fail이 안 옵니다. 통과로 처리하지 않고 실패로 올립니다.
- **JSON이 아닌 줄**: `go test`는 `-json`에서도 평문을 섞습니다. 그것 때문에
  리포트 전체를 잃지 않습니다.

## Engine A: 브라우저 없는 경로

Engine B는 진짜 Chrome을 몹니다. 지문은 완벽하지만 브라우저 프로세스가
필요합니다. 요청 몇 개만 보내면 되는 일에는 과합니다.

Engine A는 브라우저 없이 같은 0·1층 지문을 냅니다.

```sh
make enginea-check        # 골든과 비교
unkongnown capture -engine-a -o out.json
```

```go
c := enginea.New(enginea.Options{})
defer c.Close()
resp, err := c.Get(ctx, "https://example.com/")
```

### 실측 결과

사람이 직접 연 Chrome 151 골든과 대조한 결과입니다.

```
31개 검사 중 1개 불일치: js.present (설계상 없음)
```

Chrome 152 골든(2026-09-07)에서도 같습니다. 152는 확장 하나(`ca34`,
Trust Anchor Identifiers)를 더 보내는데, Chrome이 그 확장에 싣는 본문을
재서 그대로 실었습니다. ML-DSA 보정과 마찬가지로 이 확장도 끄면 골든과
어긋나야 하고, 그것을 시험이 지킵니다. [NOTES.md](NOTES.md) 참조.

Chrome 154 골든(2026-10-06)에서도 같습니다. 152→154는 JA4가 같고 `ca34`
본문만 바뀌어(206→186바이트) 본문을 다시 재서 실었습니다. UA와 `sec-ch-ua`도
골든의 154 값으로 옮겼습니다.

Chrome 159 골든(2026-12-17)에서도 같습니다. JA4와 `ca34` 본문은 154와 같고
`Accept`에 `image/jxl`이 생겼습니다. UA와 `sec-ch-ua`, `Accept`를 골든의 159
값으로 옮겼습니다.

JA4, HTTP/2 Akamai 지문, 헤더 순서, 헤더 이름 집합이 전부 일치합니다.
JS가 없는 것은 브라우저 없는 경로라 당연한 것이고, 그 외에는 어긋나는
곳이 없습니다.

### 0층: 어느 프리셋도 그대로는 안 맞았습니다

uTLS 1.8.2의 최신 Chrome 프리셋은 133이고 골든은 151입니다. 전부 재봤습니다.

| 프리셋 | JA4 | 일치 구획 |
|---|---|---|
| Chrome_133 | `t13d1516h2_8daaf6152771_`**`d8a2da3f94cd`** | 2/3 |
| Chrome_131 / 120 / 120_PQ | `t13d1516h2_8daaf6152771_02713d6af862` | 1/3 |
| Chrome_115_PQ | `t13d1515h2_8daaf6152771_f37e75b10bcc` | 1/3 |
| **골든 (Chrome 151)** | `t13d1516h2_8daaf6152771_`**`806a8c22fdea`** | - |
| Go 표준 (대조군) | `t13d1312h2_f57a46bbacb6_ab7e3b40a677` | 0/3 |

Chrome_133은 암호군과 확장이 이미 완전히 같았습니다. 어긋나는 것은 서명
알고리즘 하나뿐이었고, 원인이 정확히 이것이었습니다.

```
골든 : 0904,0905,0906,0403,0804,0401,0503,0805,0501,0806,0601
133  : ────────────────,0403,0804,0401,0503,0805,0501,0806,0601
```

`0x0904/0905/0906`은 사후양자 서명 알고리즘인 ML-DSA입니다. Chrome 151은
이 셋을 목록 **맨 앞**에 실어 보냅니다. 뒤에 붙이면 해시가 여전히
어긋납니다(JA4는 서명 알고리즘을 정렬하지 않습니다).

프리셋 스펙을 꺼내 그 셋만 앞에 넣었더니 골든과 완전히 같아졌습니다.

### 1층: x/net/http2로는 안 됩니다

`golang.org/x/net/http2`의 Transport로는 네 가지가 전부 어긋났습니다.

| | 골든 (Chrome 151) | Go의 http2 |
|---|---|---|
| SETTINGS | `1:65536,2:0,4:6291456,6:262144` | `2:0,4:4194304,5:16384,6:10485760` |
| WINDOW_UPDATE | `15663105` | `1073741824` |
| 유사헤더 순서 | `m,a,s,p` | `a,m,p,s` |
| 헤더 순서 | 정해진 순서 | 뒤섞임, `priority` 없음 |

넷 다 Transport 내부에 박혀 있어 바깥에서 바꿀 방법이 없습니다.

다만 프레임 코덱까지 새로 쓸 필요는 없었습니다. `http2.Framer`는 공개
API이고 프레임을 우리가 정한 내용과 순서로 써 줍니다. `hpack.Encoder`도
`WriteField`를 부른 순서대로 인코딩합니다. 그 둘 위에 얇은 클라이언트만
얹었습니다.

### 이어서 요청하기: 쿠키와 리퍼러

요청 하나만 보면 Engine A는 Chrome과 구분되지 않습니다. **두 번째 요청부터
갈라집니다.** 진짜 Chrome(Engine B)을 몰아 같은 흐름을 재본 결과입니다.

| 두 번째 요청 | Chrome | Engine A (고치기 전) |
|---|---|---|
| `sec-fetch-site` | `same-origin` | `none` |
| `cookie` | `sid=abc123` | 없음 |
| `referer` | 있음 | 없음 |

매 요청이 `sec-fetch-site: none`인 브라우저는 없습니다. 그것은 "사용자가
주소를 직접 쳤다"는 뜻이라, 열 번 연속 그러면 그 자체가 신호입니다.

셋 다 맞췄고, 헤더 **순서**까지 Chrome과 같습니다.

```
sec-ch-ua, …, sec-fetch-dest, referer, accept-encoding, accept-language, cookie, priority
                              ^^^^^^^                                     ^^^^^^
```

수동 골든은 첫 내비게이션만 담고 있어 이 순서를 확인할 수 없었습니다.
Engine B가 골든과 일치하는 것이 이미 검증돼 있으므로, **골든이 덮지 못하는
경우의 자**로 썼습니다.

- **쿠키**: 기본으로 저장합니다(`NoCookies`로 끔). 공개 접미사 목록을 써서
  `example.co.kr`에 심은 쿠키가 `co.kr` 전체로 새지 않게 합니다.
- **리퍼러**: 기본으로 자동입니다(`NoAutoReferer`로 끔). Chrome의 기본 정책
  `strict-origin-when-cross-origin`을 따릅니다: 같은 출처면 전체 URL,
  교차 출처면 출처만, https→http면 아예 안 보냅니다.
- **`sec-fetch-site`**: 리퍼러에서 기계적으로 유도합니다. 호출자가 리퍼러를
  직접 정하면 그에 맞춰 다시 계산합니다. 둘이 어긋나면 그 자체가 신호입니다.

### 계측기의 한계 하나

`h2fp`는 연결마다 **첫 HEADERS 프레임만** 읽습니다. 연결을 돌려쓰면 두 번째
요청의 헤더 순서를 볼 수 없고, 첫 요청의 순서가 다시 나옵니다. 엔진 문제가
아니라 계측의 한계입니다. 두 번째 요청을 재려면 연결을 끊어야 합니다.

### HTTP/1.1도 됩니다

처음에는 h2로 협상되지 않으면 오류를 냈습니다. 조용히 떨어지면 1층
지문이 통째로 달라진 채 성공한 척하게 되기 때문입니다. 판단은 맞았지만
결과적으로 **h1만 쓰는 사이트에는 요청 한 번도 못 보냈습니다.**

실측해 보니 작은 구멍이 아니었습니다.

```
h2 12곳        국내 포털·쇼핑 사이트, 글로벌 서비스
http/1.1 5곳   국내의 오래된 사이트
```

**17곳 중 5곳(29%)이고, 그 다섯이 전부 국내의 오래된 사이트**입니다.

#### h1의 지문은 h2와 다릅니다

h2는 HPACK이 헤더 이름을 소문자로 강제하지만, h1은 평문이라 대소문자가
그대로 나갑니다. **그리고 Chrome은 섞어 씁니다.**

```
Host, Connection, sec-ch-ua, sec-ch-ua-mobile, sec-ch-ua-platform,
Upgrade-Insecure-Requests, User-Agent, Accept, Sec-Fetch-Site,
Sec-Fetch-Mode, Sec-Fetch-User, Sec-Fetch-Dest,
Accept-Encoding, Accept-Language
```

`sec-ch-ua` 셋만 소문자이고 나머지는 표준형입니다. 보내는 헤더 자체도
h2와 다릅니다. h1은 `Connection: keep-alive`를 보내고 `Priority`를
보내지 않습니다.

Go의 `net/http`로는 맞출 수 없습니다. 이름을 정규화해 전부 표준형으로
만들고 순서도 알파벳으로 정렬합니다. 실측한 대조군은 헤더 5개에
표준형이었습니다. Chrome의 14개와 전혀 다릅니다.

그래서 요청은 직접 씁니다. 응답은 `http.ReadResponse`가 읽습니다.
청크 인코딩과 연결 유지 판단을 정확히 해 주므로 새로 쓸 이유가 없습니다.
지문은 보내는 쪽에만 있습니다.

#### 연결을 언제 버리는가

`net/http`의 본문은 Close에서 남은 것을 **무한정** 비웁니다. 로컬에서
8MB를 버려도 5ms라 안 보이지만, 느린 원격에서 큰 파일을 중간에 포기하면
그만큼 매달립니다. 연결 하나 살리자고 치를 값이 아닙니다.

`Content-Length`로 판단하려다 실패했습니다. 청크 인코딩이면 길이를 모르는데
그것을 전부 "끊기"로 처리하니 작은 응답까지 연결을 버렸습니다. 그래서
길이를 묻지 않고 **상한(1MB)까지 읽어 봅니다.** 그 안에 끝나면 살리고
아니면 끊습니다. 청크든 아니든 똑같이 동작합니다.

### 프록시

```go
c := enginea.New(enginea.Options{
    Proxy: "http://127.0.0.1:8080",
    // "http://사용자:암호@프록시:3128" 또는 "127.0.0.1:8080"
})
```

**CONNECT로 관만 뚫고 그 위에서 우리가 직접 TLS를 맺습니다.** 프록시가
TLS를 다시 맺으면 대상 서버가 보는 ClientHello는 우리 것이 아니라 프록시
것이 됩니다. 0층 지문이 통째로 날아갑니다. 실측으로 확인했습니다.

```
직접   t13d1516h2_8daaf6152771_806a8c22fdea
프록시  t13d1516h2_8daaf6152771_806a8c22fdea   (같음)
```

SOCKS5는 아직 안 됩니다. 협상 방식이 달라서, 지원한다고 해 놓고 엉뚱하게
동작하느니 **못 한다고 오류를 냅니다.** 조용히 무시하면 프록시를 안 타고
직접 나가면서 성공한 것처럼 보입니다.

프록시를 쓰면 WebRTC가 공인 IP를 드러내는 문제가 겉으로 나옵니다. HTTP는
프록시를 타는데 WebRTC UDP는 직접 나가서 두 IP가 어긋납니다. 브라우저
층에서 못 막는 것으로 실측했습니다. [NOTES.md](NOTES.md)의 "WebRTC" 참조.

### 두 엔진을 언제 쓰는가

| | Engine A | Engine B |
|---|---|---|
| 0·1층 지문 | Chrome과 일치 | Chrome과 일치 |
| 2~4층 (JS·DOM·하드웨어) | **없음** | 있음 |
| 브라우저 프로세스 | 불필요 | 필요 |
| 쓰임 | API 호출 | 실제 페이지 조작, 테스트 |

JS 검사를 하는 곳에는 Engine A로 못 들어갑니다. 반대로 JS를 안 보는
API 엔드포인트에 Engine B를 쓰는 것은 낭비입니다.

### CI

`.github/workflows/ci.yml`이 세 갈래로 돕니다.

| 잡 | 무엇 | 왜 |
|---|---|---|
| `quick` | 빌드·gofmt·vet·`-short` 테스트 | 브라우저 없이 빠르게 |
| `full` | 진짜 Chrome으로 전체 + JUnit 리포트 | 실제 검증 |
| `race` | 경합 검출 | 느리므로 분리 |

**건너뛴 테스트를 실패로 봅니다.** 이 저장소의 테스트 대부분은 진짜
Chrome을 띄웁니다. 브라우저를 못 찾으면 전부 조용히 건너뛰고 `go test`는
0을 돌려줍니다. 초록불인데 실제로 검증된 것은 없는 상태입니다.
실측했더니 Chrome 경로를 틀리게 준 것만으로 **75건이 소리 없이
건너뛰어졌습니다.** 그래서 `full` 갈래는 테스트 수준 skip이 하나라도
있으면 빌드를 실패시킵니다.

테스트 파일이 없는 패키지도 `skip`을 내보내는데 그것은 세지 않습니다.
건너뛴 것이 아니라 잴 것이 없는 것이라, 구분하지 않으면 CI가 늘 빨갛습니다.

실패하면 `report.xml`과 `testdata/artifacts/`(화면 사진·HTML·요약)를
아티팩트로 올립니다.

#### 러너에서 Chrome이 안 뜨던 이유

`ubuntu-24.04`는 권한 없는 user namespace를 막습니다(AppArmor). Chrome
샌드박스가 그것을 쓰므로 **기동 즉시 죽고** `DevToolsActivePort`를 남기지
못합니다. 브라우저를 띄우는 테스트 155건이 전부 같은 한 줄로 실패했습니다.

```
20s 안에 CDP 엔드포인트가 준비되지 않음:
  open /tmp/unkongnown-profile-…/DevToolsActivePort: no such file or directory
```

`--no-sandbox`로 우회하지 않습니다. 플래그 조합 자체가 지문이라, 그러면
CI가 재는 브라우저가 사람이 쓰는 브라우저와 달라집니다. 고칠 곳은 우리
브라우저가 아니라 러너입니다.

```yaml
- run: sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0
```

헤드풀로 재는 항목이 있어서 `Xvfb`도 함께 띄웁니다. 헤드리스로 바꾸면
그 측정 자체가 사라집니다.

#### Chrome은 공식 설치본으로 받습니다

`browser-actions/setup-chrome`은 v1에 둡니다. v2는 `stable` 같은 채널
이름을 주면 Chrome for Testing을 받는데, CfT는 사람이 쓰는 Chrome과 다른
브라우저입니다. 확장이 하나(`0x12e0`) 더 붙어 JA4가 바뀌고,
`Accept-Language`도 다르게 나갑니다(NOTES.md, 154 → 156). 러너도
`ubuntu-24.04`로 못 박아 두었습니다. `ubuntu-latest`가 Ubuntu 26으로 넘어가는
것과 Chrome이 올라가는 것을 한꺼번에 맞지 않기 위해서입니다.

#### 기동 실패는 이유를 말합니다

위 155건이 사흘 동안 원인 불명이었던 것은, 우리가 Chrome의 표준 에러를
버리고 있었기 때문입니다. Chrome은 죽으면서 이유를 적고 갔는데 아무도
안 들었습니다. 지금은 마지막 몇 줄이 오류에 함께 붙습니다.

```
browser: 20s 안에 CDP 엔드포인트가 준비되지 않음: … no such file or directory
Chrome이 남긴 말 (마지막 1줄):
  Failed to move to new namespace: errno = Operation not permitted
```

아무 말도 없었다면 그렇게 적습니다. 그 경우는 러너 설정이 아니라 실행
파일이나 인자를 의심할 자리입니다.

### API

| | |
|---|---|
| 이동 | `Navigate` `Back` `Forward` `Reload` `ReloadHard` `CanGoBack` `CanGoForward` |
| 조작 | `Click` `ClickAt` `Fill` `Type` `Press` `Hover` `Check` `Uncheck` `Select` `Upload` |
| 읽기 | `Text` `Texts` `Value` `Attribute` `Count` `IsVisible` `IsEnabled` `IsChecked` |
| 대기 | `WaitFor` `WaitForText` `WaitForLoad` `WaitForNetworkIdle` `WaitReady` `WaitForFile` |
| 쿠키 | `Cookies` `Cookie` `SetCookies` `ClearCookies` |
| 탭·프레임 | `NewPage` `Pages` `Activate` `ExpectPopup` `Frame` |
| 네트워크 | `Route` `Unroute` `WatchNetwork` |
| 다운로드 | `SetDownloadDir` `ExpectDownload` |
| 화면 | `Screenshot` `SetViewport` `ClearViewport` |
| 사람 흉내 | `Think` `Glance` `MoveTo` `DragTo` |
| 그 외 | `Focus` `Blur` `ScrollTo` `SelectText` `PDF` |
| 탈출구 | `Eval` `Call` `Conn` |

#### 쿠키로 세션 재사용

스위트에서 제일 흔한 절약입니다. `document.cookie`로는 HttpOnly가 안
보이는데, 정작 세션 쿠키는 거의 항상 HttpOnly입니다.

```go
saved, _ := s.Cookies(ctx)          // HttpOnly 포함
// 다음 테스트에서
s.Navigate(ctx, url)
s.SetCookies(ctx, saved...)          // 도메인은 현재 주소를 씁니다
s.Reload(ctx)
```

#### 네트워크가 조용해질 때까지

```go
s.Navigate(ctx, url)
s.WaitForNetworkIdle(ctx, 0)        // 0이면 500ms
png, _ := s.Screenshot(ctx)
```

idle보다 짧은 간격으로 이어지는 요청은 끝까지 따라갑니다. idle보다 **긴**
침묵 뒤에 시작되는 요청은 못 기다립니다. 그 시점에는 끝난 것과 구분할
방법이 없기 때문입니다.

요청 수는 세션이 **붙는 시점부터** 셉니다. 부를 때 시작하면 이미 떠 있던
요청을 못 봐서, 응답이 오기도 전에 조용하다고 답합니다.

## 어떻게 알아냈는가

이 도구의 값은 코드가 아니라 **실측**에 있습니다. 무엇을 짐작으로
넣지 않았는지, 무엇을 재고 나서 바꿨는지가 [NOTES.md](NOTES.md)에
있습니다.

- 탐지 계층 모델과 3층 대조 실험, CDP 안전 표면
- 기준선 참고값과 남은 격차
- 행동 계측(4층)과 세션 축
- WebRTC를 고치지 않기로 한 이유
- 공개 사이트 실전 계측
