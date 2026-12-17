package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"github.com/nhtakb53/unkongnown/internal/junit"
)

// cmdJUnit은 go test -json을 JUnit XML로 옮깁니다.
//
//	go test -json ./... | unkongnown junit -o report.xml -artifacts testdata/artifacts
//
// 종료 코드로 실패를 알리지 *않습니다*. 파이프에서는 go test의 종료 코드가
// 이미 사라진 뒤라, 여기서 1을 내면 "변환 실패"와 "테스트 실패"가 섞입니다.
// CI에서 빌드를 빨갛게 만드는 것은 go test의 몫이고, 이 명령의 몫은
// 리포트를 남기는 것입니다. 파이프 앞이 실패해도 리포트는 나와야 합니다.
func cmdJUnit(args []string) error {
	fs := flag.NewFlagSet("junit", flag.ExitOnError)
	out := fs.String("o", "", "결과를 쓸 파일 (비우면 표준출력)")
	in := fs.String("i", "", "읽을 파일 (비우면 표준입력)")
	name := fs.String("name", "", "리포트 이름")
	artifacts := fs.String("artifacts", "", "실패 증거 디렉터리 (unktest가 남긴 곳)")
	quiet := fs.Bool("q", false, "요약을 표준오류로 찍지 않습니다")
	if err := fs.Parse(args); err != nil {
		return err
	}

	src := io.Reader(os.Stdin)
	if *in != "" {
		f, err := os.Open(*in)
		if err != nil {
			return fmt.Errorf("입력 열기: %w", err)
		}
		defer f.Close()
		src = f
	}

	suites, err := junit.Convert(src, junit.Options{
		Name:        *name,
		ArtifactDir: *artifacts,
	})
	if err != nil {
		return err
	}

	dst := io.Writer(os.Stdout)
	if *out != "" {
		f, err := os.Create(*out)
		if err != nil {
			return fmt.Errorf("결과 파일 만들기: %w", err)
		}
		defer f.Close()
		dst = f
	}
	if _, err := suites.WriteTo(dst); err != nil {
		return err
	}

	if !*quiet {
		fmt.Fprintf(os.Stderr, "테스트 %d건 · 실패 %d건 · 건너뜀 %d건",
			suites.Tests, suites.Failures, suites.Skipped)
		if *out != "" {
			fmt.Fprintf(os.Stderr, " → %s", *out)
		}
		fmt.Fprintln(os.Stderr)
	}
	return nil
}
