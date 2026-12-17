package engine

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 파일 다운로드. 어디에 무엇이 떨어졌는지 알아야 테스트를 쓸 수 있습니다.

func contextWithTimeout(parent context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(parent, d)
}

func TestExpectDownloadReceivesFile(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	dir := t.TempDir()
	if err := s.SetDownloadDir(ctx, dir); err != nil {
		t.Fatalf("SetDownloadDir: %v", err)
	}
	if s.DownloadDir() != dir {
		t.Errorf("DownloadDir = %q, want %q", s.DownloadDir(), dir)
	}

	dl, err := s.ExpectDownload(ctx, func() error {
		return s.Click(ctx, "#download")
	})
	if err != nil {
		t.Fatalf("ExpectDownload: %v", err)
	}

	if dl.SuggestedName != "report.csv" {
		t.Errorf("SuggestedName = %q, want report.csv", dl.SuggestedName)
	}
	if !strings.Contains(dl.URL, "file.csv") {
		t.Errorf("URL = %q", dl.URL)
	}

	body, err := dl.Bytes()
	if err != nil {
		t.Fatalf("파일 읽기: %v (경로 %s)", err, dl.Path)
	}
	if !strings.Contains(string(body), "unkongnown,42") {
		t.Errorf("내용이 다름: %q", body)
	}
	// 지정한 디렉터리 안에 있어야 합니다.
	if filepath.Dir(dl.Path) != dir {
		t.Errorf("경로 = %q, %q 안이어야 함", dl.Path, dir)
	}
}

// TestExpectDownloadUsesTempDirWhenUnset은 경로를 안 정해도 동작하는지
// 확인합니다.
func TestExpectDownloadUsesTempDirWhenUnset(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	dl, err := s.ExpectDownload(ctx, func() error {
		return s.Click(ctx, "#download")
	})
	if err != nil {
		t.Fatalf("ExpectDownload: %v", err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(filepath.Dir(dl.Path)) })

	if _, err := dl.Bytes(); err != nil {
		t.Errorf("임시 경로에서 읽기 실패: %v", err)
	}
	if s.DownloadDir() == "" {
		t.Error("임시 디렉터리가 기록되지 않음")
	}
}

// TestExpectDownloadTimesOutCleanly는 다운로드가 시작조차 안 될 때
// 구체적으로 알려주는지 봅니다.
func TestExpectDownloadTimesOutCleanly(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.SetDownloadDir(ctx, t.TempDir()); err != nil {
		t.Fatalf("SetDownloadDir: %v", err)
	}

	short, cancel := contextWithTimeout(ctx, 2*time.Second)
	defer cancel()

	_, err := s.ExpectDownload(short, func() error { return nil })
	if err == nil {
		t.Fatal("다운로드가 없는데 성공함")
	}
	if !strings.Contains(err.Error(), "시작되지 않음") {
		t.Errorf("오류가 구체적이지 않음: %v", err)
	}
}

func TestWaitForFileIgnoresPartialDownload(t *testing.T) {
	s, ctx := newSession(t)
	dir := t.TempDir()

	// 받는 중인 상태를 흉내 냅니다.
	target := filepath.Join(dir, "x.bin")
	if err := os.WriteFile(target, []byte("partial"), 0o644); err != nil {
		t.Fatalf("파일 생성: %v", err)
	}
	if err := os.WriteFile(target+".crdownload", []byte(""), 0o644); err != nil {
		t.Fatalf("임시 파일 생성: %v", err)
	}

	short, cancel := contextWithTimeout(ctx, 1*time.Second)
	defer cancel()
	if _, err := s.WaitForFile(short, dir, "x.bin"); err == nil {
		t.Error("받는 중인데 완료로 판정됨")
	}

	// 임시 파일이 사라지면 완료입니다.
	_ = os.Remove(target + ".crdownload")
	got, err := s.WaitForFile(ctx, dir, "x.bin")
	if err != nil {
		t.Fatalf("WaitForFile: %v", err)
	}
	if got != target {
		t.Errorf("경로 = %q, want %q", got, target)
	}
}

// TestResolveDownloadPath는 파일 이름을 찾는 세 단계를 확인합니다.
//
// Chrome은 제안된 이름으로 저장하지만, 같은 이름이 있으면 번호를 붙입니다.
// 이름만 믿으면 그 경우를 놓칩니다.
func TestResolveDownloadPath(t *testing.T) {
	t.Run("제안 이름 그대로", func(t *testing.T) {
		dir := t.TempDir()
		want := filepath.Join(dir, "a.csv")
		if err := os.WriteFile(want, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := resolveDownloadPath(dir, downloadWillBegin{
			GUID: "g1", SuggestedName: "a.csv",
		})
		if err != nil || got != want {
			t.Errorf("got %q err %v, want %q", got, err, want)
		}
	})

	t.Run("번호가 붙은 경우", func(t *testing.T) {
		dir := t.TempDir()
		want := filepath.Join(dir, "a (1).csv")
		if err := os.WriteFile(want, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		got, err := resolveDownloadPath(dir, downloadWillBegin{
			GUID: "g1", SuggestedName: "a.csv",
		})
		if err != nil || got != want {
			t.Errorf("got %q err %v, want %q", got, err, want)
		}
	})

	t.Run("받는 중인 임시 파일 제외", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "a.crdownload"), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := resolveDownloadPath(dir, downloadWillBegin{
			GUID: "g1", SuggestedName: "a.csv",
		}); err == nil {
			t.Error("임시 파일만 있는데 성공함")
		}
	})

	t.Run("아무것도 없음", func(t *testing.T) {
		if _, err := resolveDownloadPath(t.TempDir(), downloadWillBegin{
			GUID: "g1", SuggestedName: "a.csv",
		}); err == nil {
			t.Error("빈 디렉터리인데 성공함")
		}
	})
}
