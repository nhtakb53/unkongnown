package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"golang.org/x/net/http2"

	"github.com/nhtakb53/unkongnown/engine"
	"github.com/nhtakb53/unkongnown/internal/probe"
	"github.com/nhtakb53/unkongnown/internal/selfsign"
	"github.com/nhtakb53/unkongnown/internal/session"
)

// cmdSession은 세션 축을 잽니다.
//
// 0~4층은 요청 하나의 지문을 봅니다. 이 명령은 요청들 사이의 관계를
// 봅니다 — 얼마나 빨리 넘어가는가, 연결을 돌려쓰는가, 페이지가 참조하는
// 것을 실제로 받아가는가.
//
//	unkongnown session -open   -o testdata/golden/session/human-01.json
//	unkongnown session -engine -o /tmp/engine.json
//	unkongnown session -diff testdata/golden/session/human-01.json /tmp/engine.json
func cmdSession(args []string) error {
	fs := flag.NewFlagSet("session", flag.ExitOnError)
	out := fs.String("o", "", "결과를 쓸 파일")
	label := fs.String("label", "", "캡처에 붙일 이름")
	addr := fs.String("addr", "127.0.0.1:0", "계측 서버 주소")
	timeout := fs.Duration("timeout", 120*time.Second, "흐름이 끝나기를 기다릴 시간")
	settle := fs.Duration("settle", 1500*time.Millisecond,
		"마지막 페이지의 하위 리소스를 더 기다릴 시간")

	open := fs.Bool("open", false, "기본 브라우저를 엽니다 (사람이 클릭)")
	useEngine := fs.Bool("engine", false, "unkongnown 엔진으로 흐름을 밟습니다")
	self := fs.Bool("self", false, "Go 표준 HTTP 클라이언트로 밟습니다 (JS 없음)")
	headful := fs.Bool("headful", false, "engine 모드에서 창을 띄웁니다")
	think := fs.Bool("think", false,
		"engine 모드에서 단계 사이에 Think()로 쉽니다 (세션 페이싱)")
	doDiff := fs.Bool("diff", false, "두 캡처를 비교합니다 (파일 둘을 인자로)")
	doJudge := fs.Bool("judge", false,
		"사람 표본 디렉터리로 범위를 잡고 대상 표본을 판정합니다 (디렉터리 둘을 인자로)")

	if err := fs.Parse(args); err != nil {
		return err
	}

	if *doJudge {
		return sessionJudge(fs.Args())
	}
	if *doDiff {
		return sessionDiff(fs.Args())
	}
	if *out == "" {
		return fmt.Errorf("-o가 필요합니다 (또는 -diff A B)")
	}

	cert, err := selfsign.LoadOrCreate(selfsign.DefaultCertPath(), probeHost, "127.0.0.1", "::1")
	if err != nil {
		return fmt.Errorf("인증서: %w", err)
	}

	flow := session.NewFlow(nil)
	srv := &probe.Server{
		Addr:             *addr,
		Cert:             cert,
		Handler:          flow.Handler(connIDFromRequest),
		HandshakeTimeout: 10 * time.Second,
		Log:              slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
	if err := srv.Listen(); err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	defer srv.Close()
	go func() { _ = srv.Serve() }()

	url := fmt.Sprintf("https://%s:%s/", probeHost, port(srv))
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()

	name := *label
	switch {
	case *open:
		fmt.Fprintf(os.Stderr, "브라우저에서 흐름을 끝까지 밟아 주세요:\n  %s\n\n"+
			"  목록 → 상세 → 입력 → 확인 → 완료\n\n", url)
		if err := openURL(url); err != nil {
			fmt.Fprintf(os.Stderr, "자동으로 열지 못했습니다. 직접 열어 주세요: %v\n", err)
		}
		if name == "" {
			name = "사람"
		}

	case *useEngine:
		if name == "" {
			name = "엔진"
			if *think {
				name = "엔진 (Think)"
			}
		}
		go func() {
			if err := driveFlow(ctx, url, *headful, *think); err != nil {
				fmt.Fprintf(os.Stderr, "엔진 조작: %v\n", err)
			}
		}()

	case *self:
		if name == "" {
			name = "Go 표준 클라이언트"
		}
		go func() {
			if err := walkFlowPlain(ctx, url); err != nil {
				fmt.Fprintf(os.Stderr, "표준 클라이언트: %v\n", err)
			}
		}()

	default:
		fmt.Fprintf(os.Stderr, "접속을 기다립니다:\n  %s\n", url)
	}

	if err := flow.Wait(ctx, *settle); err != nil {
		return err
	}

	hits := flow.Recorder().Hits()
	capture := &session.Capture{
		Label:   name,
		Metrics: session.Analyze(hits),
		Hits:    hits,
	}
	blob, err := session.Save(capture)
	if err != nil {
		return err
	}
	if err := os.WriteFile(*out, blob, 0o644); err != nil {
		return fmt.Errorf("저장: %w", err)
	}

	m := capture.Metrics
	fmt.Fprintf(os.Stderr,
		"요청 %d건 · 연결 %d개 · 이동 %d회 · %.1f초 → %s\n",
		m.Requests, m.Connections, m.Navigations, m.DurationMS/1000, *out)
	return nil
}

// connIDFromRequest는 요청을 실어 나른 연결의 일련번호를 꺼냅니다.
func connIDFromRequest(r *http.Request) int {
	if n, ok := probe.NetworkFrom(r.Context()); ok {
		return n.ConnID
	}
	return 0
}

// driveFlow는 우리 엔진으로 흐름을 밟습니다.
//
// 사람이 하는 것과 같은 조작만 씁니다 — 링크를 클릭하고, 칸을 채우고,
// 버튼을 누릅니다. 주소로 바로 뛰면 이동 흐름이 진짜가 아닙니다.
func driveFlow(ctx context.Context, url string, headful, think bool) error {
	s, err := engine.Open(ctx, engine.Options{
		Headless:         !headful,
		IgnoreCertErrors: true,
	})
	if err != nil {
		return err
	}
	defer s.Close()

	// 쉬는 방식을 두 가지로 나눕니다. -think가 아니면 둘 다 쉬지 않습니다.
	//
	// 어디에 무엇을 넣을지는 사람 표본에서 정했습니다. 읽어야 하는
	// 구간(목록·상세)은 1.6~5.4초로 넓게 퍼졌고, 이미 정한 것을 누르는
	// 구간은 0.58~0.90초로 거의 일정했습니다.
	read := func() error {
		if !think {
			return nil
		}
		return s.Think(ctx)
	}
	glance := func() error {
		if !think {
			return nil
		}
		return s.Glance(ctx)
	}

	steps := []struct {
		what string
		do   func() error
	}{
		{"이동", func() error { return s.Navigate(ctx, url) }},
		{"목록 읽기", read},
		{"항목 선택", func() error { return s.Click(ctx, "#pick") }},
		{"상세 대기", func() error { return s.WaitFor(ctx, "#next") }},
		// 상세에서 신청하기까지는 읽을 것이 없습니다. 사람도 0.7초쯤에
		// 바로 넘어갑니다.
		{"신청하기 직전", glance},
		{"신청하기", func() error { return s.Click(ctx, "#next") }},
		{"양식 보기", glance},
		{"이름 입력", func() error { return s.Fill(ctx, "#name", "홍길동") }},
		{"연락처 입력", func() error { return s.Fill(ctx, "#phone", "010-0000-0000") }},
		{"확인 전 망설임", read},
		{"제출", func() error { return s.Click(ctx, "#submit") }},
		{"완료 대기", func() error { return s.WaitFor(ctx, "#done") }},
	}
	for _, st := range steps {
		if err := st.do(); err != nil {
			return fmt.Errorf("%s: %w", st.what, err)
		}
	}
	return nil
}

// walkFlowPlain은 Go 표준 클라이언트로 흐름을 밟습니다.
//
// 대조군입니다. JS도 없고 하위 리소스도 안 받아갑니다. 세션 축에서
// 브라우저와 스크립트가 얼마나 다른지 보는 아래쪽 기준선입니다.
func walkFlowPlain(ctx context.Context, url string) error {
	rt := &http2.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}}
	defer rt.CloseIdleConnections()
	c := &http.Client{Transport: rt, Timeout: 20 * time.Second}

	base := url[:len(url)-1] // 끝의 "/"를 뗍니다
	for _, p := range []string{"/", "/item", "/form", "/done"} {
		req, err := http.NewRequestWithContext(ctx, "GET", base+p, nil)
		if err != nil {
			return err
		}
		resp, err := c.Do(req)
		if err != nil {
			return fmt.Errorf("GET %s: %w", p, err)
		}
		_, _ = io.Copy(io.Discard, resp.Body)
		resp.Body.Close()
	}
	return nil
}

// sessionJudge는 표본 여럿으로 판정합니다.
//
// 캡처 둘을 나란히 놓는 -diff와 다릅니다. 사람이 페이지를 읽는 시간은
// 매번 다르고 엔진 쪽도 난수라, 한 번씩 떠서 비교하면 그때그때 답이
// 달라집니다.
func sessionJudge(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("-judge는 디렉터리 두 개가 필요합니다: -judge 사람디렉터리 대상디렉터리")
	}
	humans, err := session.LoadSamples(args[0])
	if err != nil {
		return err
	}
	targets, err := session.LoadSamples(args[1])
	if err != nil {
		return err
	}
	j, err := session.Judge(humans, targets)
	if err != nil {
		return err
	}

	var b strings.Builder
	session.WriteJudgement(&b, j)
	fmt.Print(b.String())

	// 범위를 벗어난 항목이 있으면 종료 코드 1입니다. 자동화에서 쓰기
	// 위해서지, 그것이 곧 "봇으로 판정됨"을 뜻하지는 않습니다.
	if j.Outliers() > 0 {
		os.Exit(1)
	}
	return nil
}

func sessionDiff(args []string) error {
	if len(args) != 2 {
		return fmt.Errorf("-diff는 파일 두 개가 필요합니다: -diff 사람.json 대상.json")
	}
	load := func(p string) (*session.Capture, error) {
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, err
		}
		return session.Load(b)
	}
	human, err := load(args[0])
	if err != nil {
		return err
	}
	target, err := load(args[1])
	if err != nil {
		return err
	}
	fmt.Print(session.Report(human, target))
	return nil
}
