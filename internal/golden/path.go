package golden

import (
	"fmt"
	"os"
	"path/filepath"
)

// 골든 파일의 위치를 찾습니다.
//
// # 왜 상대 경로를 직접 쓰지 않는가
//
// 테스트는 자기 패키지 디렉터리에서 돕니다. 그래서 "../../testdata"처럼
// 적으면 패키지를 옮기는 순간 깨집니다.
//
// 실제로 겪었습니다. internal/engine을 engine으로 옮겼더니 한 단계가
// 줄었는데, 골든을 못 찾은 테스트들이 오류가 아니라 *건너뛰기*로
// 처리돼서 11개가 조용히 사라졌습니다. go test는 초록불이었습니다.
//
// 저장소 루트에서 풀면 어디서 부르든 같은 곳을 가리킵니다.

// Dir는 골든 디렉터리의 절대 경로입니다.
//
// go.mod가 있는 곳까지 올라가 찾습니다. 못 찾으면 오류입니다 — 조용히
// 상대 경로로 물러서면 또 같은 일이 납니다.
func Dir() (string, error) {
	root, err := repoRoot()
	if err != nil {
		return "", err
	}
	dir := filepath.Join(root, "testdata", "golden")
	if _, err := os.Stat(dir); err != nil {
		return "", fmt.Errorf("golden: 골든 디렉터리가 없습니다 (%s): %w", dir, err)
	}
	return dir, nil
}

// Path는 골든 파일 하나의 절대 경로입니다.
//
//	golden.Path("chrome-154-darwin.json")
func Path(name string) (string, error) {
	dir, err := Dir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, name), nil
}

// repoRoot는 go.mod가 있는 디렉터리를 찾습니다.
func repoRoot() (string, error) {
	dir, err := os.Getwd()
	if err != nil {
		return "", fmt.Errorf("golden: 현재 디렉터리: %w", err)
	}
	start := dir

	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return "", fmt.Errorf("golden: %s 위로 go.mod를 찾지 못했습니다", start)
		}
		dir = parent
	}
}
