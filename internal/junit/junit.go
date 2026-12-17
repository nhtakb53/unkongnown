// Package junit은 go test -json 스트림을 JUnit XML로 옮깁니다.
//
// # 왜 필요한가
//
// CI 대시보드(Jenkins·GitLab·GitHub Actions)는 JUnit XML만 읽습니다.
// go test의 사람용 출력은 읽지 못해서, 실패해도 "빌드 실패" 한 줄로만
// 보이고 어느 테스트가 왜 죽었는지 화면에 뜨지 않습니다.
//
// # 브라우저 테스트에 특별한 점
//
// 실패한 브라우저 테스트는 화면 사진과 페이지 HTML을 남깁니다(unktest).
// 그 경로를 실패 메시지에 함께 넣어야 CI에서 클릭 한 번으로 갈 수
// 있습니다. 안 그러면 XML은 있는데 증거는 못 찾는 상태가 됩니다.
package junit

import (
	"bufio"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Event는 go test -json이 한 줄에 하나씩 내보내는 사건입니다.
type Event struct {
	Time    time.Time `json:"Time"`
	Action  string    `json:"Action"` // run start pass fail skip output bench
	Package string    `json:"Package"`
	Test    string    `json:"Test"` // 비어 있으면 패키지 수준 사건
	Elapsed float64   `json:"Elapsed"`
	Output  string    `json:"Output"`
}

// Suites는 JUnit XML의 최상위입니다.
type Suites struct {
	XMLName  xml.Name `xml:"testsuites"`
	Name     string   `xml:"name,attr,omitempty"`
	Tests    int      `xml:"tests,attr"`
	Failures int      `xml:"failures,attr"`
	Skipped  int      `xml:"skipped,attr"`
	Time     string   `xml:"time,attr"`
	Suites   []Suite  `xml:"testsuite"`
}

// Suite는 패키지 하나입니다.
type Suite struct {
	Name     string `xml:"name,attr"`
	Tests    int    `xml:"tests,attr"`
	Failures int    `xml:"failures,attr"`
	Skipped  int    `xml:"skipped,attr"`
	Time     string `xml:"time,attr"`
	Cases    []Case `xml:"testcase"`
}

// Case는 테스트 하나입니다.
type Case struct {
	Name      string   `xml:"name,attr"`
	Classname string   `xml:"classname,attr"`
	Time      string   `xml:"time,attr"`
	Failure   *Failure `xml:"failure,omitempty"`
	Skipped   *Skipped `xml:"skipped,omitempty"`
	SystemOut string   `xml:"system-out,omitempty"`
}

// Failure는 실패 사유입니다.
type Failure struct {
	Message string `xml:"message,attr"`
	Type    string `xml:"type,attr,omitempty"`
	Body    string `xml:",chardata"`
}

// Skipped는 건너뛴 사유입니다.
type Skipped struct {
	Message string `xml:"message,attr"`
}

// Options는 변환 설정입니다.
type Options struct {
	// Name은 최상위 testsuites의 이름입니다.
	Name string

	// ArtifactDir가 주어지면 실패한 테스트의 증거 경로를 찾아
	// 실패 메시지에 덧붙입니다. unktest가 남긴 것과 같은 위치여야 합니다.
	ArtifactDir string
}

// 진행 중인 테스트 하나의 누적 상태입니다.
type record struct {
	pkg     string
	name    string
	output  []string
	elapsed float64
	action  string // pass fail skip
	order   int    // 처음 등장한 순서. 출력 순서를 보존합니다.
}

// Convert는 go test -json 스트림을 읽어 JUnit XML 구조를 만듭니다.
//
// 깨진 줄은 건너뜁니다. go test는 -json 모드에서도 빌드 오류를 평문으로
// 섞어 내보내는 때가 있는데, 그것 때문에 리포트 전체를 잃으면 안 됩니다.
// 대신 그 평문은 패키지 수준 출력으로 모아 둡니다.
func Convert(r io.Reader, opts Options) (*Suites, error) {
	records := make(map[string]*record)
	pkgTime := make(map[string]float64)
	pkgFailed := make(map[string]bool)
	var stray []string
	n := 0

	sc := bufio.NewScanner(r)
	// go test의 한 줄이 기본 버퍼(64KB)를 넘길 수 있습니다.
	sc.Buffer(make([]byte, 0, 64*1024), 8*1024*1024)

	for sc.Scan() {
		line := sc.Bytes()
		var ev Event
		if err := json.Unmarshal(line, &ev); err != nil {
			if s := strings.TrimSpace(string(line)); s != "" {
				stray = append(stray, s)
			}
			continue
		}

		// 패키지 수준 사건: 시간과 실패 여부만 챙깁니다.
		if ev.Test == "" {
			if ev.Elapsed > 0 {
				pkgTime[ev.Package] = ev.Elapsed
			}
			if ev.Action == "fail" {
				pkgFailed[ev.Package] = true
			}
			if ev.Action == "output" {
				if s := strings.TrimRight(ev.Output, "\n"); s != "" {
					stray = append(stray, s)
				}
			}
			continue
		}

		key := ev.Package + "\x00" + ev.Test
		rec, ok := records[key]
		if !ok {
			rec = &record{pkg: ev.Package, name: ev.Test, order: n}
			records[key] = rec
			n++
		}

		switch ev.Action {
		case "output":
			rec.output = append(rec.output, ev.Output)
		case "pass", "fail", "skip":
			rec.action = ev.Action
			rec.elapsed = ev.Elapsed
		}
	}
	if err := sc.Err(); err != nil {
		return nil, fmt.Errorf("junit: 입력 읽기: %w", err)
	}

	return assemble(records, pkgTime, pkgFailed, stray, opts), nil
}

func assemble(
	records map[string]*record,
	pkgTime map[string]float64,
	pkgFailed map[string]bool,
	stray []string,
	opts Options,
) *Suites {
	byPkg := make(map[string][]*record)
	for _, rec := range records {
		byPkg[rec.pkg] = append(byPkg[rec.pkg], rec)
	}

	// 패키지 이름이 없는 떠돌이 출력(빌드 오류 등)도 자리를 줍니다.
	// 조용히 버리면 "테스트 0건 통과"로 보여 오히려 위험합니다.
	for pkg := range pkgFailed {
		if _, ok := byPkg[pkg]; !ok {
			byPkg[pkg] = nil
		}
	}

	pkgs := make([]string, 0, len(byPkg))
	for pkg := range byPkg {
		pkgs = append(pkgs, pkg)
	}
	sort.Strings(pkgs)

	out := &Suites{Name: opts.Name}
	var total float64

	for _, pkg := range pkgs {
		recs := byPkg[pkg]
		sort.Slice(recs, func(i, j int) bool { return recs[i].order < recs[j].order })

		suite := Suite{Name: pkg, Time: secs(pkgTime[pkg])}
		for _, rec := range recs {
			c := toCase(rec, opts)
			suite.Tests++
			if c.Failure != nil {
				suite.Failures++
			}
			if c.Skipped != nil {
				suite.Skipped++
			}
			suite.Cases = append(suite.Cases, c)
		}

		// 테스트가 하나도 안 돌았는데 패키지가 실패했다면 빌드 오류입니다.
		// 보이는 자리를 만들어 주지 않으면 CI에서 통째로 사라집니다.
		if suite.Tests == 0 && pkgFailed[pkg] {
			suite.Cases = append(suite.Cases, Case{
				Name:      "빌드",
				Classname: pkg,
				Time:      "0.000",
				Failure: &Failure{
					Message: "패키지가 실패했으나 테스트 결과가 없습니다 (빌드 오류로 보입니다)",
					Type:    "build",
					Body:    strings.Join(stray, "\n"),
				},
			})
			suite.Tests, suite.Failures = 1, 1
		}

		out.Tests += suite.Tests
		out.Failures += suite.Failures
		out.Skipped += suite.Skipped
		total += pkgTime[pkg]
		out.Suites = append(out.Suites, suite)
	}

	out.Time = secs(total)
	return out
}

func toCase(rec *record, opts Options) Case {
	body := strings.Join(rec.output, "")

	c := Case{
		Name:      rec.name,
		Classname: rec.pkg,
		Time:      secs(rec.elapsed),
	}

	switch rec.action {
	case "fail":
		msg := summarize(body, "실패")
		if art := findArtifacts(opts.ArtifactDir, rec.name); art != "" {
			body += "\n증거: " + art + "\n"
			msg += "  [증거 " + art + "]"
		}
		c.Failure = &Failure{Message: msg, Type: "실패", Body: sanitize(body)}
	case "skip":
		c.Skipped = &Skipped{Message: summarize(body, "건너뜀")}
	case "":
		// pass/fail/skip을 못 본 테스트. 패닉이나 타임아웃으로 러너가
		// 통째로 죽은 경우입니다. 조용히 통과 처리하면 안 됩니다.
		c.Failure = &Failure{
			Message: "결과가 보고되지 않았습니다 (패닉이나 타임아웃 가능성)",
			Type:    "미완",
			Body:    sanitize(body),
		}
	default:
		if body != "" {
			c.SystemOut = sanitize(body)
		}
	}
	return c
}

// findArtifacts는 이 테스트가 남긴 증거 디렉터리를 찾습니다.
// unktest가 쓰는 이름 규칙과 같아야 합니다.
func findArtifacts(dir, testName string) string {
	if dir == "" {
		return ""
	}
	safe := strings.NewReplacer(
		"/", "_", " ", "_", ":", "_", "\\", "_", "*", "_", "?", "_",
	).Replace(testName)

	p := filepath.Join(dir, safe)
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		return p
	}
	return ""
}

// summarize는 CI 목록에 한 줄로 뜰 요약을 만듭니다.
//
// 어느 줄이 진짜 이유인지 고르려 하지 않습니다. go test -json 스트림에는
// t.Log와 t.Errorf를 구분할 표시가 없어서, 한 줄만 집으면 도우미가 남긴
// 메모를 실패 사유로 내거는 일이 생깁니다(실제로 겪었습니다). 그래서
// 내용이 있는 줄을 모두 이어 붙이고 길이로만 자릅니다.
//
// "=== RUN"과 "--- FAIL" 같은 틀 줄은 이름만 반복하므로 뺍니다.
func summarize(body, fallback string) string {
	var parts []string
	for _, line := range strings.Split(body, "\n") {
		s := strings.TrimSpace(line)
		if s == "" || strings.HasPrefix(s, "=== ") || strings.HasPrefix(s, "--- ") {
			continue
		}
		parts = append(parts, s)
	}
	if len(parts) == 0 {
		return fallback
	}
	return truncate(strings.Join(parts, " | "), 300)
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max]) + "…"
}

// sanitize는 XML이 담을 수 없는 제어 문자를 지웁니다.
// 테스트 출력에 ANSI 색이나 NUL이 섞이면 파서가 파일 전체를 거부합니다.
func sanitize(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\t' || r == '\n' || r == '\r':
			return r
		case r < 0x20, r == 0x7f:
			return -1
		case r >= 0xd800 && r <= 0xdfff:
			return -1
		default:
			return r
		}
	}, s)
}

func secs(f float64) string { return fmt.Sprintf("%.3f", f) }

// WriteTo는 XML 선언과 함께 리포트를 씁니다.
func (s *Suites) WriteTo(w io.Writer) (int64, error) {
	cw := &countingWriter{w: w}
	if _, err := io.WriteString(cw, xml.Header); err != nil {
		return cw.n, err
	}
	enc := xml.NewEncoder(cw)
	enc.Indent("", "  ")
	if err := enc.Encode(s); err != nil {
		return cw.n, fmt.Errorf("junit: XML 인코딩: %w", err)
	}
	_, err := io.WriteString(cw, "\n")
	return cw.n, err
}

type countingWriter struct {
	w io.Writer
	n int64
}

func (c *countingWriter) Write(p []byte) (int, error) {
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
