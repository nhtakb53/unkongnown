package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/nhtakb53/unkongnown/engine"
)

// 외부 탐지 테스트 페이지를 돌며 판정을 수집합니다.
//
// 지금까지의 계측은 전부 우리가 만든 프로브를 상대로 했습니다. 우리가
// 아는 신호만 재므로, "치명 0개"는 "우리가 아는 한 다르지 않다"는 뜻이지
// "구분 불가능"이 아닙니다.
//
// 아래 페이지들은 브라우저 지문을 분석해 보여주려고 만들어진 것들입니다.
// 우리 프로브에 없는 검사를 포함하므로, 외부 시각으로 한 번 더 확인하는
// 용도로 씁니다.
//
// 페이지마다 한 번씩만 엽니다. 결과는 셀렉터로 긁지 않고 본문 텍스트와
// 화면을 통째로 저장합니다 — 사이트 구조가 바뀌어도 깨지지 않고, 우리가
// 예상하지 못한 항목까지 남기 때문입니다.

// externalTarget은 확인할 페이지 하나입니다.
type externalTarget struct {
	name string
	url  string
	// settle은 페이지가 검사를 마칠 때까지 기다릴 시간입니다.
	// 대부분 로드 후에도 비동기로 항목을 채웁니다.
	settle time.Duration
}

// defaultTargets는 지문 분석 결과를 보여주는 공개 페이지들입니다.
var defaultTargets = []externalTarget{
	{"sannysoft", "https://bot.sannysoft.com/", 6 * time.Second},
	{"browserleaks-tls", "https://browserleaks.com/tls", 10 * time.Second},
	{"creepjs", "https://abrahamjuliot.github.io/creepjs/", 25 * time.Second},
}

func cmdExternal(args []string) error {
	fs := flag.NewFlagSet("external", flag.ExitOnError)
	out := fs.String("o", "external-report", "결과를 저장할 디렉터리")
	headful := fs.Bool("headful", false, "화면 있는 창으로 띄우기")
	lang := fs.String("lang", "", "Accept-Language (예: \"ko,en-US,en\")")
	only := fs.String("only", "", "이름이 일치하는 대상만 (쉼표 구분)")
	timeout := fs.Duration("timeout", 90*time.Second, "대상 하나당 제한 시간")
	_ = fs.Parse(args)

	targets := filterTargets(defaultTargets, *only)
	if extra := fs.Args(); len(extra) > 0 {
		for i, u := range extra {
			targets = append(targets, externalTarget{
				name:   fmt.Sprintf("custom-%d", i+1),
				url:    u,
				settle: 8 * time.Second,
			})
		}
	}
	if len(targets) == 0 {
		return fmt.Errorf("확인할 대상이 없습니다")
	}
	if err := os.MkdirAll(*out, 0o755); err != nil {
		return fmt.Errorf("결과 디렉터리 생성: %w", err)
	}

	fmt.Fprintf(os.Stderr, "\n  대상 %d개 → %s\n\n", len(targets), *out)

	var failures int
	for _, t := range targets {
		if err := visitExternal(t, *out, *headful, *lang, *timeout); err != nil {
			fmt.Fprintf(os.Stderr, "  ✗ %-18s %v\n", t.name, err)
			failures++
			continue
		}
		fmt.Fprintf(os.Stderr, "  ✓ %-18s %s\n", t.name, t.url)
	}

	fmt.Fprintf(os.Stderr, "\n  성공 %d / %d\n", len(targets)-failures, len(targets))
	fmt.Fprintf(os.Stderr, "  본문은 .txt, 화면은 .png로 저장했습니다.\n")
	fmt.Fprintf(os.Stderr, "\n  ⚠ 저장된 보고서에는 개인정보가 들어갑니다.\n")
	fmt.Fprintf(os.Stderr, "    지문 분석 페이지는 공인 IP·시간대·설치 폰트·기기 사양을\n")
	fmt.Fprintf(os.Stderr, "    화면에 표시하고, 본문을 통째로 저장하므로 그대로 담깁니다.\n")
	fmt.Fprintf(os.Stderr, "    저장소에 커밋하지 마세요.\n\n")
	if failures > 0 {
		return fmt.Errorf("%d개 대상에서 실패", failures)
	}
	return nil
}

func filterTargets(all []externalTarget, only string) []externalTarget {
	if only == "" {
		return all
	}
	want := map[string]bool{}
	for _, n := range strings.Split(only, ",") {
		want[strings.TrimSpace(n)] = true
	}
	var out []externalTarget
	for _, t := range all {
		if want[t.name] {
			out = append(out, t)
		}
	}
	return out
}

// visitExternal은 대상 하나를 열고 본문과 화면을 저장합니다.
//
// 대상마다 세션을 새로 엽니다. 한 페이지의 상태가 다음 판정에 섞이지
// 않게 하기 위해서입니다.
func visitExternal(t externalTarget, outDir string, headful bool, lang string, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	s, err := engine.Open(ctx, engine.Options{
		Headless:       !headful,
		AcceptLanguage: lang,
		Timeout:        timeout,
	})
	if err != nil {
		return fmt.Errorf("엔진 기동: %w", err)
	}
	defer s.Close()

	if err := s.Navigate(ctx, t.url); err != nil {
		return fmt.Errorf("이동: %w", err)
	}

	// 로드가 끝나도 검사가 비동기로 이어집니다. 결과가 채워질 시간을 줍니다.
	select {
	case <-time.After(t.settle):
	case <-ctx.Done():
		return ctx.Err()
	}

	var body string
	if err := s.Eval(ctx, "document.body.innerText", &body); err != nil {
		return fmt.Errorf("본문 읽기: %w", err)
	}
	txt := filepath.Join(outDir, t.name+".txt")
	header := fmt.Sprintf("# %s\n# %s\n\n", t.name, t.url)
	if err := os.WriteFile(txt, []byte(header+body), 0o644); err != nil {
		return fmt.Errorf("본문 저장: %w", err)
	}

	png, err := s.Screenshot(ctx)
	if err != nil {
		return fmt.Errorf("스크린샷: %w", err)
	}
	if err := os.WriteFile(filepath.Join(outDir, t.name+".png"), png, 0o644); err != nil {
		return fmt.Errorf("스크린샷 저장: %w", err)
	}
	return nil
}
