package engine

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/nhtakb53/unkongnown/cdp"
	"github.com/nhtakb53/unkongnown/internal/browser"
)

// fixtureHTML은 auto-wait의 각 조건을 하나씩 자극하는 시험용 페이지입니다.
//
//	#late      300ms 뒤에 나타남              → 존재 대기
//	#target    500ms 동안 덮개에 가려져 있음   → 도달 가능성 대기
//	#slider    600ms 동안 움직임               → 안정성 대기
//	#locked    400ms 뒤에 disabled가 풀림      → 활성 대기
const fixtureHTML = `<!doctype html>
<meta charset="utf-8">
<title>unkongnown fixture</title>
<style>
  body { margin: 0; font: 16px sans-serif; }
  #cover { position: fixed; inset: 0; background: rgba(0,0,0,.5); z-index: 10; }
  #slider { position: absolute; left: 0; top: 200px; width: 80px; height: 30px;
            transition: left 600ms linear; }
  button { padding: 8px 16px; }
</style>

<h1 id="heading">안녕 unkongnown</h1>
<p id="hidden-text" style="display:none">보이면 안 되는 텍스트</p>

<button id="target" data-role="primary">누르기</button>
<div id="result">아직</div>

<input id="field" value="기존값">
<div id="field-echo"></div>

<button id="locked" disabled>잠김</button>
<button id="slider">움직임</button>

<select id="picker">
  <option value="a">사과</option>
  <option value="b">바나나</option>
  <option value="c">체리</option>
</select>
<div id="picked">없음</div>

<label><input type="checkbox" id="agree"> 동의</label>
<div id="agree-state">off</div>

<button id="hovertarget">올려보기</button>
<div id="hover-state">밖</div>

<ul id="list"><li>하나</li><li>둘</li><li>셋</li></ul>

<a id="gonext" href="?page=2">다음</a>
<a id="popup" href="/inner" target="_blank">새 창</a>

<button id="callapi">API 호출</button>
<div id="api-result">아직</div>
<img id="ad" alt="광고" width="10" height="10">

<a id="download" href="/file.csv" download="report.csv">내려받기</a>

<input type="file" id="upload" multiple>
<div id="upload-state">없음</div>

<div style="margin:40px 0 0 60px">
  <iframe id="inner" src="/inner" width="320" height="160"
          style="border:4px solid #888; padding:6px"></iframe>
</div>
<div id="frame-echo">없음</div>

<div id="cover"></div>

<script>
  document.getElementById("target").addEventListener("click", (e) => {
    document.getElementById("result").textContent = "눌림:" + e.isTrusted;
  });
  document.getElementById("field").addEventListener("input", (e) => {
    document.getElementById("field-echo").textContent = e.target.value;
  });

  // 300ms 뒤 늦게 나타나는 요소
  setTimeout(() => {
    const d = document.createElement("div");
    d.id = "late";
    d.textContent = "늦게 옴";
    document.body.appendChild(d);
  }, 300);

  // 500ms 뒤 덮개 제거
  setTimeout(() => document.getElementById("cover").remove(), 500);

  // 400ms 뒤 잠금 해제
  setTimeout(() => document.getElementById("locked").disabled = false, 400);

  document.getElementById("picker").addEventListener("change", (e) => {
    document.getElementById("picked").textContent = e.target.value;
  });
  document.getElementById("agree").addEventListener("change", (e) => {
    document.getElementById("agree-state").textContent = e.target.checked ? "on" : "off";
  });
  document.getElementById("upload").addEventListener("change", (e) => {
    const names = Array.from(e.target.files, (f) => f.name + ":" + f.size);
    document.getElementById("upload-state").textContent = names.join(",");
  });
  document.getElementById("callapi").addEventListener("click", async () => {
    const out = document.getElementById("api-result");
    try {
      const res = await fetch("/api/me");
      out.textContent = res.status + ":" + (await res.text());
    } catch (e) {
      out.textContent = "실패:" + e.name;
    }
  });
  const hv = document.getElementById("hovertarget");
  hv.addEventListener("mouseover", () => {
    document.getElementById("hover-state").textContent = "안";
  });

  // 슬라이더를 즉시 움직이기 시작 (600ms 소요)
  requestAnimationFrame(() => document.getElementById("slider").style.left = "300px");
</script>
`

// innerHTML은 iframe 안에 들어가는 페이지입니다.
//
// 부모와 좌표계가 다르다는 점이 핵심입니다. 여기 버튼의 위치는 프레임
// 기준이라, 페이지 전체 좌표로 바꾸지 않으면 클릭이 빗나갑니다.
const innerHTML = `<!doctype html>
<meta charset="utf-8">
<title>inner</title>
<style>body{margin:0;font:14px sans-serif;padding:12px}</style>
<h2 id="inner-title">프레임 안</h2>
<button id="inner-button">안쪽 버튼</button>
<div id="inner-result">아직</div>
<input id="inner-field" value="">
<script>
  document.getElementById("inner-button").addEventListener("click", (e) => {
    document.getElementById("inner-result").textContent = "눌림:" + e.isTrusted;
  });
</script>
`

// newFixture는 시험용 페이지를 서빙하는 평문 HTTP 서버를 띄웁니다.
// TLS가 필요 없는 이유는 여기서 재는 것이 엔진의 동작이지 지문이 아니기 때문입니다.
func newFixture(t *testing.T) string {
	t.Helper()

	mux := http.NewServeMux()
	mux.HandleFunc("/file.csv", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/csv")
		w.Header().Set("Content-Disposition", `attachment; filename="report.csv"`)
		_, _ = w.Write([]byte("이름,값\nunkongnown,42\n"))
	})
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"from":"server"}`))
	})
	mux.HandleFunc("/inner", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(innerHTML))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(fixtureHTML))
	})

	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv.URL
}

// newSession은 헤드리스 세션을 엽니다. Chrome이 없으면 테스트를 건너뜁니다.
func newSession(t *testing.T) (*Session, context.Context) {
	t.Helper()
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	s, err := Open(ctx, Options{Headless: true, Timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = s.Close() })
	return s, ctx
}

// newSessionNoCleanup은 t.Cleanup을 걸지 않는 세션을 엽니다.
// 닫는 시점을 직접 통제해야 하는 누수 검사에서 씁니다.
func newSessionNoCleanup(t *testing.T) (*Session, context.Context) {
	t.Helper()
	if testing.Short() {
		t.Skip("실제 Chrome을 기동하므로 -short에서는 건너뜁니다")
	}
	if _, err := browser.FindExecutable(); err != nil {
		t.Skipf("Chrome을 찾을 수 없어 건너뜁니다: %v", err)
	}

	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	t.Cleanup(cancel)

	s, err := Open(ctx, Options{Headless: true, Timeout: 20 * time.Second})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return s, ctx
}

func TestNavigateAndRead(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	title, err := s.Title(ctx)
	if err != nil {
		t.Fatalf("Title: %v", err)
	}
	if title != "unkongnown fixture" {
		t.Errorf("Title = %q", title)
	}

	got, err := s.URL(ctx)
	if err != nil {
		t.Fatalf("URL: %v", err)
	}
	if !strings.HasPrefix(got, url) {
		t.Errorf("URL = %q, want %q로 시작", got, url)
	}

	text, err := s.Text(ctx, "#heading")
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if text != "안녕 unkongnown" {
		t.Errorf("Text = %q", text)
	}
}

func TestEvalAndCall(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	var n int
	if err := s.Eval(ctx, "1 + 41", &n); err != nil {
		t.Fatalf("Eval: %v", err)
	}
	if n != 42 {
		t.Errorf("Eval = %d, want 42", n)
	}

	// 프라미스는 자동으로 기다려야 합니다.
	var s2 string
	if err := s.Eval(ctx, `Promise.resolve("나중값")`, &s2); err != nil {
		t.Fatalf("Eval(promise): %v", err)
	}
	if s2 != "나중값" {
		t.Errorf("Eval(promise) = %q", s2)
	}

	// 인자는 JSON으로 심으므로 따옴표가 섞여도 코드로 해석되지 않아야 합니다.
	var echoed string
	nasty := `"); alert(1); ("`
	if err := s.Call(ctx, `(x) => x`, []any{nasty}, &echoed); err != nil {
		t.Fatalf("Call: %v", err)
	}
	if echoed != nasty {
		t.Errorf("Call = %q, want %q", echoed, nasty)
	}
}

func TestEvalReportsPageException(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	err := s.Eval(ctx, `throw new Error("의도된 실패")`, nil)
	if err == nil {
		t.Fatal("예외가 오류로 전달되지 않음")
	}
	if !strings.Contains(err.Error(), "의도된 실패") {
		t.Errorf("오류에 예외 내용이 없음: %v", err)
	}
}

// TestAutoWaitForLateElement는 나중에 나타나는 요소를 기다리는지 봅니다.
func TestAutoWaitForLateElement(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	// 페이지는 300ms 뒤에 #late를 추가합니다. sleep 없이 그냥 읽습니다.
	text, err := s.Text(ctx, "#late")
	if err != nil {
		t.Fatalf("Text(#late): %v", err)
	}
	if text != "늦게 옴" {
		t.Errorf("Text = %q", text)
	}
}

// TestAutoWaitForCovered는 덮개가 걷힐 때까지 기다리는지 봅니다.
//
// 이게 auto-wait의 핵심 가치입니다. 요소는 처음부터 DOM에 있고 보이지만,
// 전체 화면 덮개 때문에 클릭하면 덮개가 눌립니다.
func TestAutoWaitForCovered(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	started := time.Now()
	if err := s.Click(ctx, "#target"); err != nil {
		t.Fatalf("Click: %v", err)
	}
	elapsed := time.Since(started)

	// 덮개는 500ms 뒤에 사라집니다. 그 전에 클릭했다면 기다리지 않은 것입니다.
	if elapsed < 400*time.Millisecond {
		t.Errorf("덮개를 기다리지 않고 %v 만에 클릭함", elapsed)
	}

	result, err := s.Text(ctx, "#result")
	if err != nil {
		t.Fatalf("Text(#result): %v", err)
	}
	// isTrusted가 true여야 합니다. JS의 el.click()이었다면 false입니다.
	if result != "눌림:true" {
		t.Errorf("#result = %q, want 눌림:true (isTrusted가 false면 합성 이벤트)", result)
	}
}

// TestAutoWaitForDisabled는 비활성이 풀릴 때까지 기다리는지 봅니다.
func TestAutoWaitForDisabled(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	started := time.Now()
	if err := s.Click(ctx, "#locked"); err != nil {
		t.Fatalf("Click(#locked): %v", err)
	}
	// 잠금은 400ms, 덮개는 500ms 뒤에 풀립니다. 둘 다 기다려야 합니다.
	if elapsed := time.Since(started); elapsed < 400*time.Millisecond {
		t.Errorf("비활성 상태를 기다리지 않고 %v 만에 클릭함", elapsed)
	}
}

// TestAutoWaitForMoving은 애니메이션이 끝날 때까지 기다리는지 봅니다.
func TestAutoWaitForMoving(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	started := time.Now()
	pt, err := s.WaitReady(ctx, "#slider")
	if err != nil {
		t.Fatalf("WaitReady(#slider): %v", err)
	}
	// 600ms 애니메이션이 끝나야 위치가 안정됩니다.
	if elapsed := time.Since(started); elapsed < 500*time.Millisecond {
		t.Errorf("애니메이션을 기다리지 않고 %v 만에 준비됨", elapsed)
	}
	// 끝났으면 오른쪽으로 이동해 있어야 합니다 (left: 0 → 300).
	if pt.X < 300 {
		t.Errorf("애니메이션 종료 위치가 아님: x=%.0f", pt.X)
	}
}

// TestNotActionableErrorIsSpecific은 실패 이유가 구체적인지 봅니다.
// "요소 없음"과 "가려짐"은 고칠 곳이 다릅니다.
func TestNotActionableErrorIsSpecific(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	short, cancel := context.WithTimeout(ctx, 700*time.Millisecond)
	defer cancel()

	err := s.Click(short, "#does-not-exist")
	if err == nil {
		t.Fatal("없는 요소를 클릭했는데 성공함")
	}

	var na *NotActionableError
	if !errors.As(err, &na) {
		t.Fatalf("NotActionableError가 아님: %T %v", err, err)
	}
	if na.LastState != "missing" {
		t.Errorf("LastState = %q, want missing", na.LastState)
	}
	if !strings.Contains(err.Error(), "찾을 수 없음") {
		t.Errorf("오류 메시지가 구체적이지 않음: %v", err)
	}
}

func TestFillTypesRealKeys(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if err := s.Fill(ctx, "#field", "새로운 값"); err != nil {
		t.Fatalf("Fill: %v", err)
	}

	value, err := s.Value(ctx, "#field")
	if err != nil {
		t.Fatalf("Value: %v", err)
	}
	if value != "새로운 값" {
		t.Errorf("value = %q, want 새로운 값 (기존값이 남아 있으면 선택이 안 된 것)", value)
	}

	// input 이벤트가 실제로 발생했는지 봅니다. value만 덮어썼다면 여기가 비어 있습니다.
	echo, err := s.Text(ctx, "#field-echo")
	if err != nil {
		t.Fatalf("Text(#field-echo): %v", err)
	}
	if echo != "새로운 값" {
		t.Errorf("input 이벤트 미발생: echo = %q", echo)
	}
}

func TestAttribute(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	v, ok, err := s.Attribute(ctx, "#target", "data-role")
	if err != nil {
		t.Fatalf("Attribute: %v", err)
	}
	if !ok || v != "primary" {
		t.Errorf("data-role = %q, ok=%v", v, ok)
	}

	if _, ok, err = s.Attribute(ctx, "#target", "data-nope"); err != nil {
		t.Fatalf("Attribute: %v", err)
	}
	if ok {
		t.Error("없는 속성이 있다고 나옴")
	}
}

// TestTextSkipsHiddenContent는 innerText를 쓰는 이유를 검증합니다.
// textContent였다면 display:none 요소의 텍스트도 딸려옵니다.
func TestTextSkipsHiddenContent(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	text, err := s.Text(ctx, "body")
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if strings.Contains(text, "보이면 안 되는") {
		t.Errorf("숨겨진 텍스트가 포함됨: %q", text)
	}
}

// TestIsolatedWorldSurvivesNavigation은 페이지를 옮겨도 평가가 계속
// 동작하는지 봅니다. 내비게이션마다 격리 세계가 사라지므로, 엔진이 이를
// 알아서 다시 만들어야 합니다.
func TestIsolatedWorldSurvivesNavigation(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)

	for i := range 3 {
		if err := s.Navigate(ctx, url); err != nil {
			t.Fatalf("%d번째 Navigate: %v", i+1, err)
		}
		title, err := s.Title(ctx)
		if err != nil {
			t.Fatalf("%d번째 Title: %v", i+1, err)
		}
		if title != "unkongnown fixture" {
			t.Errorf("%d번째 Title = %q", i+1, title)
		}
	}
}

// TestRuntimeEnableIsForbidden은 불변식이 구조로 강제되는지 확인합니다.
//
// 규칙을 주석으로만 두면 언젠가 어깁니다. 연결 수준에서 막았으므로
// 어떤 코드 경로도 이 메서드를 부를 수 없어야 합니다.
func TestRuntimeEnableIsForbidden(t *testing.T) {
	s, ctx := newSession(t)

	err := s.Conn().Call(ctx, s.SessionID(), "Runtime.enable", nil, nil)
	if err == nil {
		t.Fatal("Runtime.enable이 호출되었음: 금지 장치가 동작하지 않음")
	}
	if !errors.Is(err, cdp.ErrForbidden) {
		t.Errorf("오류가 ErrForbidden이 아님: %v", err)
	}
	if !strings.Contains(err.Error(), "3층") {
		t.Errorf("오류에 이유가 실려 있지 않음: %v", err)
	}

	// 금지되지 않은 메서드는 정상 동작해야 합니다.
	if err := s.Conn().Call(ctx, s.SessionID(), "Page.getFrameTree", nil, nil); err != nil {
		t.Errorf("정상 메서드까지 막힘: %v", err)
	}
}

// TestNotActionableErrorSurvivesSlowCDP는 마감이 CDP 호출 중에 지나도
// 쓸모 있는 오류가 나오는지 봅니다.
//
// 부하가 있으면 액션 가능성 검사가 왕복하는 도중에 컨텍스트가 만료됩니다.
// 그때 CDP 오류를 그대로 올리면 "Runtime.evaluate 시간 초과"가 나오는데,
// 사용자는 자기 셀렉터가 왜 안 됐는지 알 길이 없습니다.
func TestNotActionableErrorSurvivesSlowCDP(t *testing.T) {
	s, ctx := newSession(t)

	mux := http.NewServeMux()
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<h1 id="t">있음</h1>`)
	})
	url := newHTTPFixture(t, mux)
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("이동: %v", err)
	}

	// 아주 짧은 마감을 줍니다. CDP 왕복 중에 지날 만큼 짧습니다.
	for _, d := range []time.Duration{time.Millisecond, 5 * time.Millisecond, 20 * time.Millisecond} {
		short, cancel := context.WithTimeout(ctx, d)
		_, err := s.WaitReady(short, "#없는요소")
		cancel()

		if err == nil {
			t.Fatalf("%v 마감인데 성공함", d)
		}
		var na *NotActionableError
		if !errors.As(err, &na) {
			t.Errorf("%v 마감에서 오류 = %T %v. NotActionableError여야 합니다", d, err, err)
			continue
		}
		if na.Selector != "#없는요소" {
			t.Errorf("셀렉터가 안 실림: %+v", na)
		}
	}
}
