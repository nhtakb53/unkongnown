package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// 폼 조작과 상태 조회. 클릭·입력·읽기만으로는 실제 테스트를 쓸 수 없습니다.

func TestSelectByValueAndLabel(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if err := s.Select(ctx, "#picker", "b"); err != nil {
		t.Fatalf("Select(값): %v", err)
	}
	if got, _ := s.Value(ctx, "#picker"); got != "b" {
		t.Errorf("value = %q, want b", got)
	}
	// change 이벤트가 실제로 발생했는지 봅니다. 페이지가 받아 적습니다.
	if got, _ := s.Text(ctx, "#picked"); got != "b" {
		t.Errorf("change 미발생: #picked = %q", got)
	}

	// 라벨로도 고를 수 있어야 합니다.
	if err := s.Select(ctx, "#picker", "체리"); err != nil {
		t.Fatalf("Select(라벨): %v", err)
	}
	if got, _ := s.Value(ctx, "#picker"); got != "c" {
		t.Errorf("라벨 선택 후 value = %q, want c", got)
	}
}

// TestSelectReportsAvailableOptions는 없는 값을 골랐을 때 오류가
// 무엇을 고를 수 있었는지 알려주는지 확인합니다.
func TestSelectReportsAvailableOptions(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	err := s.Select(ctx, "#picker", "없는값")
	if err == nil {
		t.Fatal("없는 옵션인데 성공함")
	}
	for _, want := range []string{"a", "b", "c"} {
		if !strings.Contains(err.Error(), want) {
			t.Errorf("오류에 가능한 값 %q가 없음: %v", want, err)
		}
	}
}

func TestSelectRejectsNonSelect(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	err := s.Select(ctx, "#field", "x")
	if err == nil || !strings.Contains(err.Error(), "<select>") {
		t.Errorf("오류 = %v, <select>가 아니라는 안내를 기대", err)
	}
}

// TestCheckIsIdempotent는 이미 켜진 것을 다시 켜도 꺼지지 않는지 봅니다.
// 무조건 클릭하면 상태가 뒤집힙니다.
func TestCheckIsIdempotent(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if got, _ := s.IsChecked(ctx, "#agree"); got {
		t.Fatal("처음부터 켜져 있음")
	}

	for i := range 3 {
		if err := s.Check(ctx, "#agree"); err != nil {
			t.Fatalf("%d번째 Check: %v", i+1, err)
		}
		if got, _ := s.IsChecked(ctx, "#agree"); !got {
			t.Fatalf("%d번째 Check 후 꺼져 있음", i+1)
		}
	}
	// change 이벤트가 실제로 발생했는지.
	if got, _ := s.Text(ctx, "#agree-state"); got != "on" {
		t.Errorf("#agree-state = %q, want on", got)
	}

	for i := range 3 {
		if err := s.Uncheck(ctx, "#agree"); err != nil {
			t.Fatalf("%d번째 Uncheck: %v", i+1, err)
		}
		if got, _ := s.IsChecked(ctx, "#agree"); got {
			t.Fatalf("%d번째 Uncheck 후 켜져 있음", i+1)
		}
	}
}

func TestIsCheckedRejectsNonCheckable(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if _, err := s.IsChecked(ctx, "#heading"); err == nil {
		t.Error("체크 가능한 요소가 아닌데 오류가 없음")
	}
}

func TestHoverFiresMouseOver(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if got, _ := s.Text(ctx, "#hover-state"); got != "밖" {
		t.Fatalf("초기 상태가 %q", got)
	}
	if err := s.Hover(ctx, "#hovertarget"); err != nil {
		t.Fatalf("Hover: %v", err)
	}
	if got, _ := s.Text(ctx, "#hover-state"); got != "안" {
		t.Errorf("#hover-state = %q, want 안 (mouseover 미발생)", got)
	}
}

func TestCountAndTexts(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	n, err := s.Count(ctx, "#list li")
	if err != nil {
		t.Fatalf("Count: %v", err)
	}
	if n != 3 {
		t.Errorf("Count = %d, want 3", n)
	}
	if n, _ := s.Count(ctx, ".nope"); n != 0 {
		t.Errorf("없는 셀렉터 Count = %d, want 0", n)
	}

	texts, err := s.Texts(ctx, "#list li")
	if err != nil {
		t.Fatalf("Texts: %v", err)
	}
	if strings.Join(texts, ",") != "하나,둘,셋" {
		t.Errorf("Texts = %v", texts)
	}
}

func TestVisibilityAndEnabledPredicates(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if ok, _ := s.IsVisible(ctx, "#heading"); !ok {
		t.Error("#heading이 안 보인다고 나옴")
	}
	if ok, _ := s.IsVisible(ctx, "#hidden-text"); ok {
		t.Error("display:none인데 보인다고 나옴")
	}
	if ok, _ := s.IsVisible(ctx, ".nope"); ok {
		t.Error("없는 요소가 보인다고 나옴")
	}

	if ok, _ := s.IsEnabled(ctx, "#target"); !ok {
		t.Error("#target이 비활성이라고 나옴")
	}
	// #locked는 400ms 뒤에 풀리므로 지금은 비활성입니다.
	if ok, _ := s.IsEnabled(ctx, "#locked"); ok {
		t.Error("disabled인데 활성이라고 나옴")
	}
}

// TestClickAndWaitFollowsNavigation은 클릭이 일으킨 이동을 기다리는지
// 확인합니다. 그냥 Click하면 이동 전 페이지를 보게 됩니다.
func TestClickAndWaitFollowsNavigation(t *testing.T) {
	s, ctx := newSession(t)
	url := newFixture(t)
	if err := s.Navigate(ctx, url); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	if err := s.ClickAndWait(ctx, "#gonext"); err != nil {
		t.Fatalf("ClickAndWait: %v", err)
	}

	got, err := s.URL(ctx)
	if err != nil {
		t.Fatalf("URL: %v", err)
	}
	if !strings.Contains(got, "page=2") {
		t.Errorf("URL = %q, want page=2 포함", got)
	}

	// 이동 후에도 평가가 계속 동작해야 합니다 (격리 세계 재생성).
	if title, err := s.Title(ctx); err != nil || title != "unkongnown fixture" {
		t.Errorf("이동 후 Title = %q, err = %v", title, err)
	}
}

func TestScreenshotReturnsPNG(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	img, err := s.Screenshot(ctx)
	if err != nil {
		t.Fatalf("Screenshot: %v", err)
	}
	if len(img) < 1000 {
		t.Errorf("스크린샷이 %d바이트뿐입니다. 빈 화면일 수 있습니다", len(img))
	}
	// PNG 매직 넘버.
	if !bytes.HasPrefix(img, []byte{0x89, 'P', 'N', 'G', 0x0d, 0x0a, 0x1a, 0x0a}) {
		t.Errorf("PNG가 아님: %x", img[:min(8, len(img))])
	}
}

// TestScreenshotStaysQuiet은 스크린샷이 3층 흔적을 남기지 않는지
// 재확인합니다. 표면 실측과 별개로 엔진 경로에서도 봅니다.
func TestScreenshotStaysQuiet(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	for range 3 {
		if _, err := s.Screenshot(ctx); err != nil {
			t.Fatalf("Screenshot: %v", err)
		}
	}

	var fired bool
	if err := s.Eval(ctx, `(() => {
	  let f = false;
	  const trap = new Proxy({}, { ownKeys() { f = true; return []; } });
	  console.groupEnd(Object.create(trap));
	  return f;
	})()`, &fired); err != nil {
		t.Fatalf("프로브 평가: %v", err)
	}
	if fired {
		t.Error("스크린샷 후 3층 프로브가 발동함")
	}
}

func TestSelectRequiresValue(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}
	if err := s.Select(ctx, "#picker"); err == nil {
		t.Error("값을 안 줬는데 오류가 없음")
	}
}

// TestHumanizedInteractionsAreNotInstant는 사람 흉내가 켜진 상태에서
// 조작이 즉시 끝나지 않는지 확인합니다.
func TestHumanizedInteractionsAreNotInstant(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	started := time.Now()
	if err := s.Fill(ctx, "#field", "안녕하세요"); err != nil {
		t.Fatalf("Fill: %v", err)
	}
	// 5글자면 사람 기준 최소 수백 밀리초입니다.
	if elapsed := time.Since(started); elapsed < 300*time.Millisecond {
		t.Errorf("5글자를 %v 만에 입력: 사람 흉내가 동작하지 않는 것으로 보임", elapsed)
	}
}

// --- 파일 업로드 ---

func TestUploadAttachesFile(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	dir := t.TempDir()
	path := filepath.Join(dir, "hello.txt")
	if err := os.WriteFile(path, []byte("unkongnown"), 0o644); err != nil {
		t.Fatalf("파일 생성: %v", err)
	}

	if err := s.Upload(ctx, "#upload", path); err != nil {
		t.Fatalf("Upload: %v", err)
	}

	// 페이지가 change 이벤트를 받아 이름과 크기를 적습니다.
	got, err := s.Text(ctx, "#upload-state")
	if err != nil {
		t.Fatalf("Text: %v", err)
	}
	if got != "hello.txt:10" {
		t.Errorf("#upload-state = %q, want hello.txt:10", got)
	}
}

func TestUploadMultipleFiles(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	dir := t.TempDir()
	var paths []string
	for _, n := range []string{"a.txt", "b.txt"} {
		p := filepath.Join(dir, n)
		if err := os.WriteFile(p, []byte("xy"), 0o644); err != nil {
			t.Fatalf("파일 생성: %v", err)
		}
		paths = append(paths, p)
	}

	if err := s.Upload(ctx, "#upload", paths...); err != nil {
		t.Fatalf("Upload: %v", err)
	}
	got, _ := s.Text(ctx, "#upload-state")
	if got != "a.txt:2,b.txt:2" {
		t.Errorf("#upload-state = %q", got)
	}
}

// TestUploadRejectsMissingFile은 없는 파일을 구체적으로 알려주는지 봅니다.
// CDP가 내는 오류는 어느 경로가 문제인지 알려주지 않습니다.
func TestUploadRejectsMissingFile(t *testing.T) {
	s, ctx := newSession(t)
	if err := s.Navigate(ctx, newFixture(t)); err != nil {
		t.Fatalf("Navigate: %v", err)
	}

	err := s.Upload(ctx, "#upload", filepath.Join(t.TempDir(), "없는파일.txt"))
	if err == nil {
		t.Fatal("없는 파일인데 성공함")
	}
	if !strings.Contains(err.Error(), "없는파일.txt") {
		t.Errorf("오류에 파일명이 없음: %v", err)
	}

	if err := s.Upload(ctx, "#upload"); err == nil {
		t.Error("파일을 안 줬는데 오류가 없음")
	}
}
