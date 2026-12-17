package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// 파일 다운로드.
//
// 브라우저는 기본적으로 다운로드를 사용자에게 물어보거나 기본 폴더에
// 떨어뜨립니다. 테스트에서는 어디에 무엇이 떨어졌는지 알아야 하므로
// 경로를 지정하고 완료까지 기다립니다.
//
// Browser.setDownloadBehavior가 3층 프로브에 걸리지 않는 것은 실측으로
// 확인했습니다.

// Download는 완료된 다운로드 하나입니다.
type Download struct {
	// Path는 저장된 파일의 전체 경로입니다.
	Path string
	// SuggestedName은 서버가 제안한 파일 이름입니다.
	SuggestedName string
	// URL은 내려받은 주소입니다.
	URL string
}

// Bytes는 내려받은 파일 내용을 읽습니다.
func (d *Download) Bytes() ([]byte, error) {
	return os.ReadFile(d.Path)
}

// downloadProgress는 Browser.downloadProgress 이벤트입니다.
type downloadProgress struct {
	GUID  string `json:"guid"`
	State string `json:"state"` // inProgress | completed | canceled
}

// downloadWillBegin은 Browser.downloadWillBegin 이벤트입니다.
type downloadWillBegin struct {
	GUID          string `json:"guid"`
	URL           string `json:"url"`
	SuggestedName string `json:"suggestedFilename"`
}

// SetDownloadDir는 다운로드를 받을 디렉터리를 정합니다.
//
// 브라우저 수준 설정이라 이 브라우저의 모든 탭에 적용됩니다.
func (s *Session) SetDownloadDir(ctx context.Context, dir string) error {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	abs, err := filepath.Abs(dir)
	if err != nil {
		return fmt.Errorf("engine: 다운로드 경로 해석: %w", err)
	}
	if err := os.MkdirAll(abs, 0o755); err != nil {
		return fmt.Errorf("engine: 다운로드 디렉터리 생성: %w", err)
	}
	return s.setDownloadBehavior(ctx, abs)
}

func (s *Session) setDownloadBehavior(ctx context.Context, dir string) error {
	// eventsEnabled를 켜야 진행 상황을 알 수 있습니다. 켜지 않으면
	// 파일이 언제 다 받아졌는지 알 방법이 없어 폴링에 의존하게 됩니다.
	if err := s.conn.Call(ctx, "", "Browser.setDownloadBehavior", map[string]any{
		"behavior":      "allow",
		"downloadPath":  dir,
		"eventsEnabled": true,
	}, nil); err != nil {
		return fmt.Errorf("engine: 다운로드 설정: %w", err)
	}
	s.mu.Lock()
	s.downloadDir = dir
	s.mu.Unlock()
	return nil
}

// DownloadDir는 현재 설정된 다운로드 디렉터리입니다.
func (s *Session) DownloadDir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.downloadDir
}

// ExpectDownload는 trigger가 시작하는 다운로드를 끝까지 기다립니다.
//
// 구독을 trigger *이전에* 겁니다. 다운로드는 클릭 직후 시작되므로,
// 클릭하고 나서 구독하면 시작 알림을 놓칩니다.
//
// SetDownloadDir를 미리 부르지 않았다면 임시 디렉터리를 만들어 씁니다.
// 그 디렉터리는 지우지 않습니다 — 받은 파일을 호출자가 읽어야 합니다.
//
//	dl, err := s.ExpectDownload(ctx, func() error {
//	    return s.Click(ctx, "a.export")
//	})
//	data, _ := dl.Bytes()
func (s *Session) ExpectDownload(ctx context.Context, trigger func() error) (*Download, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	dir := s.DownloadDir()
	if dir == "" {
		tmp, err := os.MkdirTemp("", "unkongnown-download-")
		if err != nil {
			return nil, fmt.Errorf("engine: 임시 다운로드 디렉터리: %w", err)
		}
		if err := s.setDownloadBehavior(ctx, tmp); err != nil {
			return nil, err
		}
		dir = tmp
	}

	begin, unsubBegin := s.conn.Subscribe("Browser.downloadWillBegin")
	defer unsubBegin()
	progress, unsubProgress := s.conn.Subscribe("Browser.downloadProgress")
	defer unsubProgress()

	if err := trigger(); err != nil {
		return nil, err
	}

	// 시작 알림에서 파일 이름을, 진행 알림에서 완료 시점을 얻습니다.
	// 둘의 도착 순서는 보장되지 않으므로 각각 받아 짝을 맞춥니다.
	var started downloadWillBegin
	var haveStart bool
	var doneGUID string

	for {
		if haveStart && doneGUID == started.GUID {
			path, err := resolveDownloadPath(dir, started)
			if err != nil {
				return nil, err
			}
			return &Download{
				Path:          path,
				SuggestedName: started.SuggestedName,
				URL:           started.URL,
			}, nil
		}

		select {
		case ev := <-begin:
			var b downloadWillBegin
			if json.Unmarshal(ev.Params, &b) == nil && b.GUID != "" {
				started, haveStart = b, true
			}

		case ev := <-progress:
			var p downloadProgress
			if json.Unmarshal(ev.Params, &p) != nil {
				continue
			}
			switch p.State {
			case "completed":
				doneGUID = p.GUID
			case "canceled":
				return nil, fmt.Errorf("engine: 다운로드가 취소됨 (%s)", p.GUID)
			}

		case <-s.conn.Done():
			return nil, errors.New("engine: 다운로드 대기 중 연결이 끊김")
		case <-ctx.Done():
			if !haveStart {
				return nil, fmt.Errorf("engine: 다운로드가 시작되지 않음: %w", ctx.Err())
			}
			return nil, fmt.Errorf("engine: 다운로드가 끝나지 않음 (%s): %w",
				started.SuggestedName, ctx.Err())
		}
	}
}

// resolveDownloadPath는 받은 파일이 실제로 어디에 떨어졌는지 찾습니다.
//
// Chrome은 GUID가 아니라 제안된 이름으로 저장합니다. 다만 같은 이름이
// 이미 있으면 "report (1).csv"처럼 번호를 붙이므로, 이름만 믿을 수
// 없습니다. 세 단계로 찾습니다.
func resolveDownloadPath(dir string, b downloadWillBegin) (string, error) {
	if b.SuggestedName != "" {
		p := filepath.Join(dir, b.SuggestedName)
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	// 일부 구성에서는 GUID를 파일 이름으로 씁니다.
	if p := filepath.Join(dir, b.GUID); fileExists(p) {
		return p, nil
	}

	// 번호가 붙었거나 이름이 바뀐 경우. 가장 최근에 생긴 파일을 고릅니다.
	newest, err := newestFile(dir)
	if err != nil {
		return "", err
	}
	if newest == "" {
		return "", fmt.Errorf("engine: %s에 받은 파일이 없습니다 (제안 이름 %q)",
			dir, b.SuggestedName)
	}
	return newest, nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// newestFile은 디렉터리에서 가장 최근에 수정된 파일을 돌려줍니다.
// 받는 중인 임시 파일은 제외합니다.
func newestFile(dir string) (string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return "", fmt.Errorf("engine: 다운로드 디렉터리 읽기: %w", err)
	}

	var best string
	var bestAt time.Time
	for _, e := range entries {
		if e.IsDir() || filepath.Ext(e.Name()) == ".crdownload" {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if best == "" || info.ModTime().After(bestAt) {
			best, bestAt = filepath.Join(dir, e.Name()), info.ModTime()
		}
	}
	return best, nil
}

// WaitForFile은 디렉터리에 파일이 나타날 때까지 기다립니다.
//
// 다운로드 이벤트를 쓸 수 없는 상황을 위한 대안입니다. 브라우저는 받는
// 중인 파일에 .crdownload를 붙였다가 완료 시 이름을 바꾸므로, 그 접미사가
// 사라진 것을 완료로 봅니다.
func (s *Session) WaitForFile(ctx context.Context, dir, name string) (string, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	target := filepath.Join(dir, name)
	for {
		if _, err := os.Stat(target); err == nil {
			// 아직 받는 중이면 임시 파일이 함께 있습니다.
			if _, err := os.Stat(target + ".crdownload"); os.IsNotExist(err) {
				return target, nil
			}
		}
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("engine: %s가 나타나지 않음: %w", target, ctx.Err())
		case <-time.After(s.opts.pollInterval()):
		}
	}
}
