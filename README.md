# unkongnown

[한국어](README.ko.md)

> On the Internet, nobody knows you're a dog.
>
> Peter Steiner, *The New Yorker*, 1993

The name is *unknown* with *kong* hidden inside. Kong is Dalkong, the dog behind
this project.

A Go library for stealth browser automation. It drives a real Chrome over CDP
(Engine B), or sends requests with Chrome's network fingerprint and no browser
at all (Engine A).

## Why it exists

The measuring instrument was built before any stealth feature. If you cannot
measure how your automation differs from a real Chrome, everything built on top
of it is a guess. unkongnown records a client's fingerprint with a probe server,
compares it with a golden baseline captured from a Chrome opened by hand, and
turns the difference into a to-do list.

```
 real Chrome, opened by hand ─┐
                              ├─▶ probe server ─▶ golden.json ⟷ actual.json ─▶ diff ─▶ to-do list
 unkongnown ───────────────────┘
```

The fingerprint is measured in layers, and this README refers to them by number.

| Layer | What |
|---|---|
| 0 | TLS (JA4), HTTP/2 SETTINGS and pseudo-header order |
| 1 | HTTP header names, values and send order |
| 2 | JS globals (`navigator.webdriver`, globals left by automation tools) |
| 3 | Automation protocol side effects (`Runtime.enable`) |
| 4 | Hardware (WebGL, canvas, audio, fonts) and behaviour (mouse paths, key timing) |

## What works / what doesn't

| Use | Status |
|---|---|
| E2E tests for your own app | Works. `unktest` plugs into `go test` and keeps evidence when a test fails |
| Driving a browser from a service or CLI | Works. Import `engine` directly |
| Fingerprint measurement (layers 0–4 plus a session axis) | Works. A Chrome opened by hand is the baseline |
| Requests with Chrome's fingerprint, no browser | Works (`enginea`). Both HTTP/2 and HTTP/1.1 |
| **Engine A where the site checks JS** | Does not work. Layers 2–4 do not exist; use Engine B |
| **Solving CAPTCHAs** | Not done. This is not what the tool is for |
| **Avoiding rate limits** | Does not work. Limits on request counts have nothing to do with fingerprints |

Automation-revealing gaps are 0 in all three engine modes. bot.sannysoft.com
reports 0 detections and CreepJS reports 0% headless, 0% stealth. See
[Measurements](#measurements).

## Responsible use

Use unkongnown only on your own services or on targets you have permission to
automate. Follow the target site's terms of service and robots.txt.

Do not use it for ticket or seat scalping, mass account creation, getting around
access restrictions or payment and authentication steps, or high-volume requests
that put load on someone else's service.

unkongnown does not solve CAPTCHAs and does not evade rate limits.

## Install

```sh
go get github.com/nhtakb53/unkongnown
```

Chrome must be installed. It is looked up in the standard install locations;
set `UNKONGNOWN_CHROME` to use a specific binary.

```
github.com/nhtakb53/unkongnown/engine    drives a browser (Engine B)
github.com/nhtakb53/unkongnown/enginea   sends requests without a browser (Engine A)
github.com/nhtakb53/unkongnown/cdp       raw CDP calls (escape hatch)
github.com/nhtakb53/unkongnown/unktest    go test integration
```

## Quick start

```go
s, err := engine.Open(ctx, engine.Options{Headless: true})
if err != nil {
    return err   // errors.Is(err, engine.ErrNoBrowser) when Chrome is not found
}
defer s.Close()

s.Navigate(ctx, "https://example.com")
s.Fill(ctx, "#email", "a@b.com")             // real key events, human rhythm
s.Select(ctx, "#plan", "pro")
s.Check(ctx, "#agree")
s.ClickAndWait(ctx, "button[type=submit]")   // waits for the navigation

n, _ := s.Count(ctx, ".result-row")
png, _ := s.Screenshot(ctx)
```

## Engine B: a real Chrome over CDP

`engine` drives an installed Chrome over the Chrome DevTools Protocol. One
invariant holds: **`Runtime.enable` is never called.** It is forbidden at the
connection level (`cdp.Conn.Forbid`), so no code path can call it, and so is
`Console.enable`, which turns Runtime on implicitly. Both switch on the layer-3
fingerprint. JS runs through `Runtime.evaluate` in an isolated world, which
shares the DOM with the page but not its JS globals.

Every action waits until the element is present, visible, enabled, stable
across two frames and not covered (`elementFromPoint` returns it or a
descendant). On failure `NotActionableError` carries the last observed state.
Mouse and keys go through `Input.dispatchMouseEvent` and `dispatchKeyEvent` with
human-like timing and paths; JS `el.click()` is not used because it gives
`isTrusted: false`. `Select` is the exception: native drop-downs are drawn by
the OS, so it works through JS and its `change` event has `isTrusted: false`.

Only one flag is added, `--disable-blink-features=AutomationControlled`, because
the set of flags is itself a fingerprint. Attaching CDP makes Chrome report
`navigator.webdriver` as true, headless or not (measured). The flag turns that
off inside Blink and keeps a `native-getter`, where a JS override leaves a
`js-getter`. `NoStealthArgs: true` removes it for control experiments.

| | |
|---|---|
| Navigate, read | `Navigate` `URL` `Title` `Back` `Forward` `Reload` `ReloadHard` `Text` `Texts` `Value` `Attribute` `Count` |
| Act | `Click` `ClickAt` `ClickAndWait` `Fill` `Type` `Press` `Hover` `Check` `Uncheck` `Select` `Upload` |
| State, wait | `IsVisible` `IsEnabled` `IsChecked` `WaitFor` `WaitForText` `WaitForLoad` `WaitForNetworkIdle` `WaitReady` |
| Cookies, downloads | `Cookies` `Cookie` `SetCookies` `ClearCookies` `SetDownloadDir` `ExpectDownload` `WaitForFile` |
| Tabs, frames | `NewPage` `Pages` `Activate` `ExpectPopup` `Frame` |
| Network, screen | `Route` `Unroute` `WatchNetwork` `Screenshot` `SetViewport` `ClearViewport` `PDF` |
| Pacing, escape hatch | `Think` `Glance` `MoveTo` `DragTo` · `Eval` `Call` `Conn` |

```go
// No request is left paused: unmatched requests and handlers that fail or
// decide nothing all pass through.
s.Route(ctx, "*/api/me", func(r *engine.Route) error {
    return r.Fulfill(200, "application/json", []byte(`{"id":1}`))
})

popup, _ := s.ExpectPopup(ctx, func() error { return s.Click(ctx, "button.sso-login") })
defer popup.Close()             // closes only that tab
f, _ := s.Frame(ctx, "iframe#payment")
f.Fill(ctx, "#card", "4242424242424242")

s.Think(ctx)                    // a page that needs reading: 1400±900 ms
s.Glance(ctx)                   // a click already decided: 704±128 ms
```

Each run gets a new, completely empty temporary profile by default, and a
visitor who is new every time stands out. `engine.Options{ProfileName: "default"}`
keeps a named profile between runs; reusing it changed only `navigator.connection`
(a measured RTT) out of 95 checks.

## Engine A: Chrome's fingerprint without a browser

Engine A sends the same layer 0 and 1 fingerprint as Chrome without a browser
process. It has no JS, so layers 2–4 do not exist.

```go
c := enginea.New(enginea.Options{})   // Options{Proxy: "http://127.0.0.1:8080"} for an HTTP proxy
defer c.Close()
resp, err := c.Get(ctx, "https://example.com/")   // c.Do(req) for any *http.Request
```

- **TLS.** uTLS 1.8.2's newest Chrome preset (Chrome_133) differed from the
  Chrome 151 golden only in signature algorithms; putting the three ML-DSA
  algorithms (`0x0904/0905/0906`) at the front made the JA4 identical. The Trust
  Anchor Identifiers extension (`ca34`, added in Chrome 152) is sent with the
  body measured from Chrome.
- **HTTP/2.** The `x/net/http2` Transport differs from Chrome in SETTINGS,
  WINDOW_UPDATE, pseudo-header order and header order, all fixed inside it.
  Engine A is a thin client on the public `http2.Framer` and `hpack.Encoder`.
- **HTTP/1.1.** Of 17 sites checked, 5 (29%) spoke only HTTP/1.1. In h1 Chrome
  mixes header-name case (the three `sec-ch-ua` headers are lower case), sends
  `Connection: keep-alive` and no `Priority`. `net/http` canonicalises and sorts
  header names, so Engine A writes h1 requests itself.
- **Follow-up requests.** Engine A keeps cookies (`NoCookies` turns this off),
  sets the referer by Chrome's default `strict-origin-when-cross-origin` policy
  (`NoAutoReferer`) and derives `sec-fetch-site` from it, so a second request
  does not go out as `sec-fetch-site: none` with no cookie or referer.
- **Proxy.** Engine A tunnels with CONNECT and does the TLS handshake itself,
  so the target sees its ClientHello, not the proxy's. SOCKS5 returns an error.

| | Engine A | Engine B |
|---|---|---|
| Layers 0–1 | match Chrome | match Chrome |
| Layers 2–4 (JS, DOM, hardware) | **none** | present |
| Browser process | not needed | needed |
| Use for | API calls | real page interaction, tests |

## Measurements

From NOTES.md. Goldens are captures of Chrome opened by hand on macOS
(Chrome 151, then 152, 154 and 159) and Windows 11 (Chrome 151, then 159).

**Automation-revealing gaps** against the hand-opened Chrome 151 baseline
(`go test ./engine/ -run TestCriticalGapsAreZero -v`):

| Mode | Critical (reveals automation) | Environmental (device differences) |
|---|---|---|
| Headless, default | **0** | 10 |
| Headless + locale | **0** | 7 |
| Headful + locale | **0** | 4 |

Critical fields are `tls.*`, `h2.*`, `js.cdp.*`, `js.automation.*`,
`js.navigator.webdriver` and `js.native.*`; with the 152 and 159 goldens the
count was again 0 in all three modes. The four left in headful mode are three
window-size fields and `navigator.connection` (a measured RTT).

**Fingerprint analysis sites** (public pages, each read once): bot.sannysoft.com
0 detections (passed 4, ok 20, fail 0); CreepJS 0% headless, 0% stealth.

**Engine A** against the Chrome 151, 152, 154 and 159 goldens: 1 mismatch in 31
checks, `js.present`, absent by design.

**Layer 3.** CDP probes are checked with positive and negative controls (the
same page, with and without `Runtime.enable` before load). Of 18 CDP operations
measured, only `Runtime.enable` trips the probe. When a V8 change in Chrome 152
silenced one probe, the positive control caught it.

**Session axis.** On a five-step flow the engine made 16 requests (5 documents,
4 stylesheets, 4 scripts, 2 images, 1 XHR, 6 conditional); Go's standard client
made 4, none of them subresources.

**Behaviour.** Against five samples of one person on one fixture page, the
mean of five engine runs is within range on 14 of 21 metrics (2 before
human-like input was added). The other 7 are within ±2.8σ.

## Using it in go test (unktest)

```go
import "github.com/nhtakb53/unkongnown/unktest"

func TestLogin(t *testing.T) {
    s := unktest.New(t, unktest.Options{})
    ctx := s.Context()

    s.Navigate(ctx, "https://example.com/login")
    s.Fill(ctx, "#id", "user")
    s.Click(ctx, "button[type=submit]")

    s.Logf("login submitted")   // also written to summary.txt on failure
    if err := s.WaitFor(ctx, ".dashboard"); err != nil {
        t.Fatalf("dashboard did not appear: %v", err)
    }
}
```

The test is skipped when Chrome is not found or with `-short`. A failed test
leaves `testdata/artifacts/TestLogin/` with `screen.png`, `page.html` and
`summary.txt`; `UNKONGNOWN_ARTIFACTS` or `Options.ArtifactDir` moves it.

Network errors are collected by default through the `Log` domain, which the
page cannot see. JS errors are opt-in (`unktest.Options{CaptureJSErrors: true}`)
because collecting them means injecting into the page's main world, where
`"__wkErrors" in globalThis` becomes true. Use it for your own app.

## CLI

```sh
unkongnown probe                          # start the probe server, show each visitor's fingerprint
unkongnown capture -o FILE -open          # open the default browser (golden baseline)
unkongnown capture -o FILE -engine        # open with the unkongnown engine (self-measurement)
unkongnown capture -o FILE -self          # Go standard client (no JS)
unkongnown capture -o FILE -engine-a      # Engine A (no browser, no JS)
unkongnown diff [-all] GOLDEN ACTUAL      # compare two captures (exit code 1 on mismatch)
unkongnown junit -i out.json -o report.xml -artifacts testdata/artifacts   # go test -json → JUnit
```

`-engine` also takes `-headful`, `-lang "ko,en-US,en"` and `-profile NAME`.
`make build` writes `bin/unkongnown`; `make selfcheck` and `make enginea-check`
diff Engine B and Engine A against the golden; `make help` lists the rest.

Re-capture the golden with `make golden` from a Chrome opened by hand with
DevTools closed, and discard the first capture: getting past the certificate
warning reloads the page and adds `Cache-Control: max-age=0`. When Chrome's
major version moves, `TestGoldenIsNotStale` fails and `unkongnown diff` warns
above the differences.

## Limitations

These are facts measured on a few machines, not guarantees.

- Engine A cannot be used where a site checks JS.
- The goldens were captured on a Korean-locale Chrome, so Engine A sends
  `Accept-Language: ko,en-US;q=0.9,en;q=0.8` unless you set
  `enginea.Options.AcceptLanguage`. For Engine B, set
  `engine.Options.AcceptLanguage` (`-lang` on the CLI).
- Headless mode has gaps that cannot be fixed from outside: `outerWidth` and
  `outerHeight` are 0 when fingerprint scripts read them, the screen is 800×600
  with `screen` equal to `avail`, and the device pixel ratio is 1. Run headful
  if that matters.
- `Select` fires `change` with `isTrusted: false`.
- Mouse and key behaviour is still outside the human range on 7 of 21 metrics.
- WebRTC exposes the public IP, as in any browser. Behind a proxy, WebRTC UDP
  goes directly, so the two IPs disagree. Chrome's WebRTC IP-handling flags had
  no effect (Chrome 151), so this is not changed at the browser layer.
- There is no Linux baseline yet, so Linux runs compare against the macOS golden.
  Chrome for Testing differs from branded Chrome (an extra extension, `0x12e0`,
  changes the JA4), so CI installs branded Chrome.

## Further reading

- [README.ko.md](README.ko.md): the full README, in Korean (downloads, cookies,
  frames, CI setup, how goldens track Chrome versions).
- [NOTES.md](NOTES.md): the measurement log, in Korean (layer model, CDP safe
  surface, baseline values, remaining gaps, behaviour and session axis, WebRTC).

## License

MIT. See [LICENSE](LICENSE).
