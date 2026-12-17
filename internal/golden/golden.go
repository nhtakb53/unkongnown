// Package golden은 지문 캡처를 파일로 저장하고 서로 비교합니다.
//
// 쓰는 방식은 이렇습니다. 사람이 직접 연 진짜 Chrome으로 한 번 캡처해서
// 골든 파일을 남겨두고, 나중에 unkongnown이 몬 브라우저로 다시 캡처해서
// 둘을 비교합니다. 차이 목록이 곧 고쳐야 할 항목입니다.
//
// 비교의 핵심은 해시가 아니라 목록입니다. JA4 해시가 다르다는 사실은
// "뭔가 다르다"만 알려주지만, 암호/확장 목록의 집합 차이는 "무엇이 다른지"를
// 바로 보여줍니다.
package golden

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/nhtakb53/unkongnown/internal/h2fp"
	"github.com/nhtakb53/unkongnown/internal/ja4"
	"github.com/nhtakb53/unkongnown/internal/jsprobe"
	"github.com/nhtakb53/unkongnown/internal/probe"
)

// Save는 캡처를 JSON 파일로 씁니다. 상위 디렉터리는 필요하면 만듭니다.
func Save(path string, c *probe.Capture) error {
	if dir := filepath.Dir(path); dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("golden: 디렉터리 생성: %w", err)
		}
	}

	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return fmt.Errorf("golden: 직렬화: %w", err)
	}
	b = append(b, '\n')

	if err := os.WriteFile(path, b, 0o644); err != nil {
		return fmt.Errorf("golden: 쓰기: %w", err)
	}
	return nil
}

// Load는 저장된 캡처를 읽어들입니다.
func Load(path string) (*probe.Capture, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("golden: 읽기: %w", err)
	}
	var c probe.Capture
	if err := json.Unmarshal(b, &c); err != nil {
		return nil, fmt.Errorf("golden: %s 파싱: %w", path, err)
	}
	return &c, nil
}

// Entry는 비교 항목 하나의 결과입니다.
type Entry struct {
	Field string
	Equal bool

	// 단일 값 비교일 때 채워집니다.
	Want string
	Got  string

	// 집합 비교일 때 채워집니다. 어떤 원소가 더 있고 없는지만 봅니다.
	IsSet    bool
	OnlyWant []string
	OnlyGot  []string
	WantSize int
	GotSize  int

	// 순열 비교일 때 채워집니다. 원소가 같아도 순서가 다르면 불일치입니다.
	// HTTP/2의 SETTINGS나 의사헤더처럼 순서 자체가 지문인 항목에 씁니다.
	IsSeq   bool
	WantSeq []string
	GotSeq  []string

	// Incomparable이 참이면 양쪽을 견줄 수 없는 항목입니다.
	//
	// 한쪽에만 있는 프로브가 그렇습니다. 골든을 뜬 뒤에 프로브가
	// 추가되면 옛 골든에는 그 항목이 아예 없는데, 그것을 불일치로 세면
	// 실제보다 나빠 보입니다. 프로브는 앞으로도 늘어나므로 골든을 다시
	// 뜨는 것으로는 계속 해결되지 않습니다.
	Incomparable bool
	// Reason은 왜 견줄 수 없는지입니다.
	Reason string
}

// Diff는 두 캡처의 비교 결과입니다.
type Diff struct {
	WantLabel string
	GotLabel  string
	Entries   []Entry

	// WantBrowser/GotBrowser는 각 캡처를 만든 Chrome의 major입니다.
	// 0이면 알 수 없습니다 — 브라우저가 아닌 클라이언트로 뜬 캡처이거나,
	// 버전을 남기기 전에 뜬 옛 골든입니다.
	WantBrowser int
	GotBrowser  int
}

// Stale은 두 캡처가 서로 다른 Chrome major에서 나왔는지 봅니다.
//
// # 왜 필요한가
//
// Chrome은 조용히 자동 업데이트됩니다. 그러면 낡은 골든과 계속 견주게
// 되는데, 버전 때문에 생긴 차이가 엔진 때문에 생긴 차이와 똑같은 모양으로
// 섞여 나옵니다. 그것을 모르고 보면 멀쩡한 엔진을 의심하며 시간을
// 씁니다. 원인을 먼저 말해 주는 것이 이 검사입니다.
//
// # 왜 major만 보는가
//
// Chrome은 몇 주에 한 번 패치를 냅니다. 그때마다 다시 뜨라고 하면 아무도
// 안 지킵니다. 지문이 실제로 움직이는 단위는 major입니다 — ML-DSA 서명
// 알고리즘이 151에서 들어온 것이 그런 경우입니다.
//
// # 왜 모를 때는 거짓인가
//
// 한쪽이 Go 표준 클라이언트나 Engine A면 브라우저 버전이라는 것이 아예
// 없습니다. 그것을 낡음으로 보면 정상 비교마다 경고가 뜨고, 늘 뜨는
// 경고는 아무도 안 읽습니다.
func (d Diff) Stale() bool {
	if d.WantBrowser == 0 || d.GotBrowser == 0 {
		return false
	}
	return d.WantBrowser != d.GotBrowser
}

// Mismatches는 불일치 항목 수입니다.
// Mismatches는 실제로 어긋난 항목 수입니다.
// 견줄 수 없는 항목은 세지 않습니다.
func (d Diff) Mismatches() int {
	n := 0
	for _, e := range d.Entries {
		if !e.Equal && !e.Incomparable {
			n++
		}
	}
	return n
}

// Incomparables는 견줄 수 없어 세지 않은 항목 수입니다.
func (d Diff) Incomparables() int {
	n := 0
	for _, e := range d.Entries {
		if e.Incomparable {
			n++
		}
	}
	return n
}

// Equal은 모든 항목이 일치하는지 여부입니다.
func (d Diff) Equal() bool { return d.Mismatches() == 0 }

// Compare는 want(골든)와 got(실제)를 비교합니다.
func Compare(want, got *probe.Capture) Diff {
	d := Diff{
		WantLabel:   labelOf(want, "golden"),
		GotLabel:    labelOf(got, "actual"),
		WantBrowser: want.BrowserMajor(),
		GotBrowser:  got.BrowserMajor(),
	}

	// --- 0층: TLS ---
	if want.Network != nil && got.Network != nil {
		w, g := want.Network, got.Network

		d.add("tls.ja4", w.JA4.JA4, g.JA4.JA4)
		d.add("tls.version", w.JA4.TLSVersion, g.JA4.TLSVersion)
		d.add("tls.sni", w.JA4.SNI, g.JA4.SNI)
		d.add("tls.alpn_chars", w.JA4.ALPNChars, g.JA4.ALPNChars)
		d.add("tls.negotiated_alpn", w.ALPN, g.ALPN)
		d.add("tls.negotiated_cipher", w.CipherName, g.CipherName)

		// JA4_r을 쪼개서 목록 단위로 비교합니다. 여기가 실제로 쓸모 있는 부분입니다.
		wr, werr := ja4.ParseR(w.JA4.JA4R)
		gr, gerr := ja4.ParseR(g.JA4.JA4R)
		if werr == nil && gerr == nil {
			d.addSet("tls.ciphers", wr.Ciphers, gr.Ciphers)
			d.addSet("tls.extensions", wr.Extensions, gr.Extensions)
			d.addSet("tls.sig_algs", wr.SigAlgs, gr.SigAlgs)
		}
	}

	// --- 0층: HTTP/2 프레임 ---
	switch {
	case want.HTTP2 != nil && got.HTTP2 != nil:
		w, g := want.HTTP2, got.HTTP2

		d.add("h2.akamai", w.Akamai, g.Akamai)
		// SETTINGS는 값뿐 아니라 보내는 순서와 개수도 지문입니다.
		d.addSeq("h2.settings", settingList(w.Settings), settingList(g.Settings))
		d.add("h2.window_update", fmt.Sprint(w.WindowUpdate), fmt.Sprint(g.WindowUpdate))
		d.addSeq("h2.pseudo_header_order", w.PseudoHeaderOrder, g.PseudoHeaderOrder)

	case (want.HTTP2 == nil) != (got.HTTP2 == nil):
		// 한쪽만 HTTP/2로 붙은 것 자체가 차이입니다.
		d.add("h2.present", presence(want.HTTP2 != nil), presence(got.HTTP2 != nil))
	}

	// --- 1층: HTTP ---
	if want.HTTP != nil && got.HTTP != nil {
		w, g := want.HTTP, got.HTTP

		d.add("http.proto", w.Proto, g.Proto)
		d.add("http.user_agent", w.UserAgent, g.UserAgent)
		d.addSet("http.header_names", w.HeaderNames, g.HeaderNames)
		// 어떤 헤더를 보내느냐와 별개로, 보내는 순서도 지문입니다.
		d.addSeq("http.header_order", w.HeaderOrder, g.HeaderOrder)

		// 양쪽 모두에 있는 헤더는 값도 비교합니다.
		for _, name := range w.HeaderNames {
			gv, ok := g.Headers[name]
			if !ok {
				continue // 존재 여부는 header_names 집합 비교에서 이미 잡힙니다.
			}
			d.add("http.header."+name,
				strings.Join(w.Headers[name], ", "),
				strings.Join(gv, ", "))
		}
	}

	// --- 2~4층: JS 프로브 ---
	compareJS(&d, want.JS, got.JS)

	return d
}

// compareJS는 브라우저 안에서 실행한 프로브 결과를 키 단위로 비교합니다.
//
// 프로브 목록은 양쪽 합집합으로 잡습니다. 한쪽에만 있는 키는 그쪽 브라우저에만
// 있는 API이거나 프로브가 추가/제거된 경우이며, 어느 쪽이든 차이입니다.
func compareJS(d *Diff, want, got *jsprobe.Result) {
	switch {
	case want == nil && got == nil:
		return
	case want == nil || got == nil:
		d.add("js.present", presence(want != nil), presence(got != nil))
		return
	}

	keys := make(map[string]struct{}, len(want.Probes)+len(got.Probes))
	for k := range want.Probes {
		keys[k] = struct{}{}
	}
	for k := range got.Probes {
		keys[k] = struct{}{}
	}

	names := make([]string, 0, len(keys))
	for k := range keys {
		names = append(names, k)
	}
	sort.Strings(names)

	for _, k := range names {
		_, inWant := want.Probes[k]
		_, inGot := got.Probes[k]

		if inWant && inGot {
			d.add("js."+k, probeValue(want, k), probeValue(got, k))
			continue
		}

		// 한쪽에만 있으면 견줄 수 없습니다. 값이 다른 것이 아니라
		// 비교 대상이 없는 것입니다.
		reason := "골든에 이 프로브가 없습니다 (골든을 뜬 뒤에 추가된 항목)"
		if inWant {
			reason = "이번 측정에 이 프로브가 없습니다 (실패했다면 js.errors에 잡힙니다)"
		}
		d.addIncomparable("js."+k, probeValue(want, k), probeValue(got, k), reason)
	}

	// 어떤 프로브가 실패했는지도 지문입니다. 없는 API를 부르면 던지므로,
	// 실패 목록이 다르면 브라우저 환경이 다르다는 뜻입니다.
	d.addSet("js.errors", errorKeys(want), errorKeys(got))
}

// probeValue는 프로브 값을 비교용 문자열로 만듭니다.
// 키가 아예 없는 경우와 값이 없는 경우를 구분합니다.
func probeValue(r *jsprobe.Result, key string) string {
	if _, ok := r.Probes[key]; !ok {
		return "(프로브 없음)"
	}
	return r.Value(key)
}

func errorKeys(r *jsprobe.Result) []string {
	out := make([]string, 0, len(r.Errors))
	for k := range r.Errors {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// addIncomparable은 견줄 수 없는 항목을 기록합니다.
// 보고서에는 보이되 어긋난 것으로 세지 않습니다.
func (d *Diff) addIncomparable(field, want, got, reason string) {
	d.Entries = append(d.Entries, Entry{
		Field:        field,
		Equal:        false,
		Want:         want,
		Got:          got,
		Incomparable: true,
		Reason:       reason,
	})
}

func (d *Diff) add(field, want, got string) {
	d.Entries = append(d.Entries, Entry{
		Field: field,
		Equal: want == got,
		Want:  want,
		Got:   got,
	})
}

func (d *Diff) addSet(field string, want, got []string) {
	onlyWant := subtract(want, got)
	onlyGot := subtract(got, want)
	d.Entries = append(d.Entries, Entry{
		Field:    field,
		Equal:    len(onlyWant) == 0 && len(onlyGot) == 0,
		IsSet:    true,
		OnlyWant: onlyWant,
		OnlyGot:  onlyGot,
		WantSize: len(want),
		GotSize:  len(got),
	})
}

// addSeq는 순서를 포함해 비교합니다. 원소가 같아도 순서가 다르면 불일치입니다.
func (d *Diff) addSeq(field string, want, got []string) {
	equal := len(want) == len(got)
	if equal {
		for i := range want {
			if want[i] != got[i] {
				equal = false
				break
			}
		}
	}
	d.Entries = append(d.Entries, Entry{
		Field:   field,
		Equal:   equal,
		IsSeq:   true,
		WantSeq: want,
		GotSeq:  got,
	})
}

// settingList는 SETTINGS 파라미터를 "이름=값" 형태의 순서 있는 목록으로 만듭니다.
func settingList(ss []h2fp.Setting) []string {
	out := make([]string, len(ss))
	for i, s := range ss {
		out[i] = fmt.Sprintf("%s=%d", s.Name, s.Value)
	}
	return out
}

func presence(b bool) string {
	if b {
		return "있음"
	}
	return "없음"
}

// subtract는 a에는 있고 b에는 없는 원소를 정렬해 돌려줍니다.
func subtract(a, b []string) []string {
	inB := make(map[string]struct{}, len(b))
	for _, v := range b {
		inB[v] = struct{}{}
	}
	var out []string
	for _, v := range a {
		if _, ok := inB[v]; !ok {
			out = append(out, v)
		}
	}
	sort.Strings(out)
	return out
}

func labelOf(c *probe.Capture, fallback string) string {
	if c.Label != "" {
		return c.Label
	}
	return fallback
}

// Write는 비교 결과를 사람이 읽을 형태로 출력합니다.
// showEqual이 참이면 일치한 항목도 함께 보여줍니다.
func (d Diff) Write(w io.Writer, showEqual bool) {
	fmt.Fprintf(w, "\n  golden  %s\n", d.WantLabel)
	fmt.Fprintf(w, "  actual  %s\n\n", d.GotLabel)

	// 낡음 경고는 차이 목록보다 먼저 나와야 합니다. 뒤에 붙이면 사람이
	// 이미 불일치를 스무 줄 훑으며 틀린 가설을 세운 뒤입니다.
	if d.Stale() {
		fmt.Fprintf(w, "  ⚠ 골든이 낡았습니다 — Chrome %d에서 뜬 기준선을 Chrome %d와 견주고 있습니다.\n",
			d.WantBrowser, d.GotBrowser)
		fmt.Fprintf(w, "    아래 차이 중 일부는 엔진이 아니라 버전 때문입니다.\n")
		fmt.Fprintf(w, "    make golden 으로 기준선을 다시 뜨십시오.\n\n")
	}

	for _, e := range d.Entries {
		if e.Equal && !showEqual {
			continue
		}
		if e.Equal {
			fmt.Fprintf(w, "  ✓ %s\n", e.Field)
			continue
		}

		if e.Incomparable {
			fmt.Fprintf(w, "  ※ %s  (견줄 수 없음)\n", e.Field)
			fmt.Fprintf(w, "      golden  %s\n", e.Want)
			fmt.Fprintf(w, "      actual  %s\n", e.Got)
			fmt.Fprintf(w, "      %s\n\n", e.Reason)
			continue
		}

		if e.IsSet {
			fmt.Fprintf(w, "  ✗ %s  (%d개 → %d개)\n", e.Field, e.WantSize, e.GotSize)
			writeList(w, "golden에만", e.OnlyWant)
			writeList(w, "actual에만", e.OnlyGot)
			fmt.Fprintln(w)
			continue
		}

		if e.IsSeq {
			fmt.Fprintf(w, "  ✗ %s  (순서 포함 비교)\n", e.Field)
			writeList(w, "golden    ", e.WantSeq)
			writeList(w, "actual    ", e.GotSeq)
			fmt.Fprintln(w)
			continue
		}

		fmt.Fprintf(w, "  ✗ %s\n", e.Field)
		fmt.Fprintf(w, "      golden  %s\n", orDash(e.Want))
		fmt.Fprintf(w, "      actual  %s\n\n", orDash(e.Got))
	}

	switch n := d.Incomparables(); {
	case d.Equal():
		fmt.Fprintf(w, "  일치 — %d개 항목 전부 동일\n", len(d.Entries))
	case n > 0:
		fmt.Fprintf(w, "  %d개 불일치 / %d개 검사 (※ %d개는 견줄 수 없어 세지 않음)\n",
			d.Mismatches(), len(d.Entries)-n, n)
	default:
		fmt.Fprintf(w, "  %d개 불일치 / %d개 검사\n", d.Mismatches(), len(d.Entries))
	}

	// -all로 돌리면 위쪽 경고가 화면 밖으로 밀려납니다. 판정 옆에 한 번
	// 더 답니다.
	if d.Stale() {
		fmt.Fprintf(w, "  ⚠ 기준선 Chrome %d · 지금 %d — 위 차이에 버전 몫이 섞여 있습니다.\n",
			d.WantBrowser, d.GotBrowser)
	}
	fmt.Fprintln(w)
}

// writeList는 항목 목록을 한 줄에 10개씩 끊어 출력합니다.
func writeList(w io.Writer, prefix string, items []string) {
	if len(items) == 0 {
		fmt.Fprintf(w, "      %s  없음\n", prefix)
		return
	}
	fmt.Fprintf(w, "      %s %d개\n", prefix, len(items))
	for i := 0; i < len(items); i += 10 {
		end := min(i+10, len(items))
		fmt.Fprintf(w, "        %s\n", strings.Join(items[i:end], " "))
	}
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}
