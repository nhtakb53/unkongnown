package session

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Flow는 세션을 재기 위한 작은 다단계 사이트입니다.
//
// # 왜 한 페이지로는 안 되는가
//
// 세션 축에서 재려는 것은 "요청들 사이의 관계"입니다. 페이지가 하나면
// 이동이 없어 생각시간이 없고, 흐름도 없고, 캐시 재방문도 없습니다.
// 그래서 최소한 이동이 몇 번 일어나는 흐름이 필요합니다.
//
// 흐름은 일부러 평범하게 짰습니다. 목록을 보고 → 항목을 고르고 →
// 양식을 채워 보내고 → 결과를 봅니다. 신청이나 로그인이 다 이 모양입니다.
//
//	GET  /            목록. CSS·JS·이미지를 딸고 있습니다.
//	GET  /item        상세. 같은 CSS를 다시 부릅니다(캐시 재방문 관측점).
//	GET  /form        입력 양식.
//	POST /submit      제출 → /done으로 보냅니다.
//	GET  /done        끝. 여기 닿으면 세션 완료로 봅니다.
//	GET  /api/stock   상세에서 부르는 XHR.
type Flow struct {
	rec *Recorder

	mu   sync.Mutex
	done chan struct{}
}

// NewFlow는 흐름 사이트를 만듭니다.
func NewFlow(rec *Recorder) *Flow {
	if rec == nil {
		rec = &Recorder{}
	}
	return &Flow{rec: rec, done: make(chan struct{})}
}

// Recorder는 이 흐름이 쓰는 기록기입니다.
func (f *Flow) Recorder() *Recorder { return f.rec }

// Handler는 흐름 사이트를 제공합니다.
//
// connID는 요청에서 연결 일련번호를 꺼냅니다. nil이면 연결 재사용을
// 재지 못하므로, 실제 계측에서는 반드시 넘겨야 합니다.
func (f *Flow) Handler(connID ConnIDFunc) http.Handler {
	mux := http.NewServeMux()

	mux.HandleFunc("GET /", func(w http.ResponseWriter, r *http.Request) {
		// ServeMux의 "/"는 아무 경로나 받습니다. 오타를 조용히 200으로
		// 답하면 흐름이 틀어져도 모릅니다.
		if r.URL.Path != "/" {
			http.NotFound(w, r)
			return
		}
		writeHTML(w, pageList)
	})
	mux.HandleFunc("GET /item", func(w http.ResponseWriter, r *http.Request) {
		writeHTML(w, pageItem)
	})
	mux.HandleFunc("GET /form", func(w http.ResponseWriter, r *http.Request) {
		writeHTML(w, pageForm)
	})
	mux.HandleFunc("POST /submit", func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "/done", http.StatusSeeOther)
	})
	mux.HandleFunc("GET /done", func(w http.ResponseWriter, r *http.Request) {
		writeHTML(w, pageDone)
		f.finish()
	})

	// 정적 자산. ETag를 붙여야 재방문 시 조건부 요청이 옵니다.
	mux.HandleFunc("GET /s/app.css", asset("text/css", assetCSS))
	mux.HandleFunc("GET /s/app.js", asset("application/javascript", assetJS))
	mux.HandleFunc("GET /s/pic.png", asset("image/png", string(pixelPNG)))
	mux.HandleFunc("GET /favicon.ico", asset("image/png", string(pixelPNG)))

	mux.HandleFunc("GET /api/stock", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"남은수량":3}`))
	})

	return f.rec.Wrap(mux, connID)
}

func (f *Flow) finish() {
	f.mu.Lock()
	defer f.mu.Unlock()
	select {
	case <-f.done:
	default:
		close(f.done)
	}
}

// Wait는 흐름이 /done에 닿을 때까지 기다립니다.
//
// 닿은 뒤에도 조용해질 때까지 더 기다립니다. 마지막 페이지의 하위
// 리소스가 아직 오는 중일 수 있는데, 그것까지 세어야 종류별 집계가
// 맞습니다.
//
// # 고정 시간이 아니라 정적 상태로 기다립니다
//
// 처음에는 settle만큼 무조건 잤습니다. 그런데 빠르게 지나간 세션에서
// 하위 리소스 하나가 그 창을 넘겨 도착해 요청 수가 16이 아니라 15로
// 잡히는 일이 있었습니다. 같은 흐름인데 셈이 달라지면 비교가 성립하지
// 않습니다.
//
// settle 동안 새 요청이 하나도 없으면 끝난 것으로 봅니다. 늦게 오는
// 것이 있으면 그만큼 더 기다리되, 광고나 폴링처럼 끝없이 오는 페이지에
// 매달리지 않도록 상한을 둡니다.
func (f *Flow) Wait(ctx context.Context, settle time.Duration) error {
	select {
	case <-f.done:
	case <-ctx.Done():
		if n := len(f.rec.Hits()); n > 0 {
			return fmt.Errorf("흐름이 %d건에서 멈췄습니다 (마지막: %s): %w",
				n, lastPath(f.rec.Hits()), ctx.Err())
		}
		return errors.New("접속이 없었습니다: " + ctx.Err().Error())
	}

	if settle > 0 {
		f.waitQuiet(ctx, settle)
	}
	return nil
}

// maxSettleFactor는 정적 대기의 상한입니다. settle의 몇 배까지
// 기다릴지 정합니다.
const maxSettleFactor = 8

// waitQuiet은 settle 동안 새 요청이 없을 때까지 기다립니다.
func (f *Flow) waitQuiet(ctx context.Context, settle time.Duration) {
	deadline := time.Now().Add(settle * maxSettleFactor)
	step := settle / 8
	if step < 25*time.Millisecond {
		step = 25 * time.Millisecond
	}

	last := len(f.rec.Hits())
	quietSince := time.Now()

	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(step):
		}

		if n := len(f.rec.Hits()); n != last {
			last, quietSince = n, time.Now()
		}
		if time.Since(quietSince) >= settle {
			return // 조용해졌습니다.
		}
		if time.Now().After(deadline) {
			return // 끝없이 오는 페이지. 여기서 끊습니다.
		}
	}
}

func lastPath(hits []Hit) string {
	if len(hits) == 0 {
		return "(없음)"
	}
	return hits[len(hits)-1].Path
}

func writeHTML(w http.ResponseWriter, body string) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 문서는 캐시하지 않습니다. 재검증 관측은 정적 자산에서 봅니다.
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte(body))
}

// asset은 ETag가 붙은 정적 자산을 제공합니다.
//
// ETag가 없으면 브라우저가 재방문에도 조건부 요청을 보내지 않아서,
// 캐시 행동이라는 관측점 자체가 사라집니다.
func asset(contentType, body string) http.HandlerFunc {
	etag := fmt.Sprintf(`"%x"`, len(body)*31+int(body[0]))
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("ETag", etag)
		w.Header().Set("Cache-Control", "max-age=0, must-revalidate")

		if match := r.Header.Get("If-None-Match"); match != "" &&
			strings.Contains(match, etag) {
			w.WriteHeader(http.StatusNotModified)
			return
		}
		_, _ = w.Write([]byte(body))
	}
}

const shell = `<!doctype html><html lang="ko"><head>
<meta charset="utf-8"><title>%s</title>
<link rel="stylesheet" href="/s/app.css">
<script src="/s/app.js" defer></script>
</head><body>%s</body></html>`

var (
	pageList = fmt.Sprintf(shell, "목록", `
<h1>상품 목록</h1>
<img src="/s/pic.png" alt="상품 사진" width="16" height="16">
<ul id="list">
  <li><a id="pick" href="/item">서울 → 부산 09:00</a></li>
  <li><a href="/item">서울 → 부산 10:00</a></li>
</ul>`)

	pageItem = fmt.Sprintf(shell, "상세", `
<h1>서울 → 부산 09:00</h1>
<p id="stock">확인 중…</p>
<a id="next" href="/form">신청하기</a>
<script>
fetch("/api/stock").then(r => r.json()).then(d => {
  document.getElementById("stock").textContent = "남은 수량 " + d["남은수량"];
});
</script>`)

	pageForm = fmt.Sprintf(shell, "입력", `
<h1>신청 정보</h1>
<form method="post" action="/submit">
  <input id="name" name="name" placeholder="이름">
  <input id="phone" name="phone" placeholder="연락처">
  <button id="submit" type="submit">확인</button>
</form>`)

	pageDone = fmt.Sprintf(shell, "완료", `
<h1 id="done">신청 완료</h1>
<p>세션 계측이 끝났습니다.</p>`)
)

const assetCSS = `body{font-family:system-ui,sans-serif;margin:2rem;max-width:40rem}
h1{font-size:1.4rem}
a{display:inline-block;padding:.4rem 0}
input,button{display:block;margin:.4rem 0;padding:.4rem;font:inherit}`

const assetJS = `document.documentElement.dataset.ready = "1";`

// pixelPNG는 1×1 투명 PNG입니다. 이미지 요청 하나를 만들기 위한 최소 크기.
var pixelPNG = []byte{
	0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a,
	0x00, 0x00, 0x00, 0x0d, 'I', 'H', 'D', 'R',
	0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
	0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4, 0x89,
	0x00, 0x00, 0x00, 0x0a, 'I', 'D', 'A', 'T',
	0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00, 0x05, 0x00, 0x01,
	0x0d, 0x0a, 0x2d, 0xb4,
	0x00, 0x00, 0x00, 0x00, 'I', 'E', 'N', 'D', 0xae, 0x42, 0x60, 0x82,
}
