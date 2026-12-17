package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"
)

const profilePage = `<!doctype html><html><body><h1 id="t">x</h1>
<script>
(async () => {
  const out = {};
  out.historyLength = history.length;
  out.localStorageKeys = localStorage.length;
  out.cookieCount = document.cookie ? document.cookie.split(";").length : 0;
  try {
    const e = await navigator.storage.estimate();
    out.storageUsage = e.usage;
  } catch (err) { out.storageUsage = -1; }
  try {
    const st = [];
    for (const n of ["geolocation", "notifications"]) {
      try { st.push(n + "=" + (await navigator.permissions.query({name: n})).state); }
      catch (e) { st.push(n + "=오류"); }
    }
    out.permissions = st.join(" ");
  } catch (err) { out.permissions = "오류"; }
  try { out.indexedDBCount = (await indexedDB.databases()).length; }
  catch (err) { out.indexedDBCount = -1; }

  // 흔적을 남깁니다. 다음 번에 남아 있는지 보기 위해서입니다.
  localStorage.setItem("방문", "1");
  document.cookie = "seen=1; path=/";
  // 열리기를 기다립니다. indexedDB.open은 비동기라, 기다리지 않고
  // 브라우저를 닫으면 아무것도 안 남습니다 — 실제로 느린 러너에서
  // localStorage만 남고 IndexedDB는 비어 있었습니다.
  //
  // 실패해도 여기서 멈추면 안 됩니다. 아래 결과 쓰기가 안 되면 시험이
  // 원인도 모른 채 대기하다 죽습니다.
  try {
    await new Promise((resolve, reject) => {
      const req = indexedDB.open("흔적", 1);
      req.onupgradeneeded = () => req.result.createObjectStore("s");
      req.onsuccess = () => { req.result.close(); resolve(); };
      req.onerror = () => reject(req.error);
      req.onblocked = () => reject(new Error("blocked"));
    });
    out.indexedDBWritten = true;
  } catch (err) { out.indexedDBWritten = String(err); }

  // 결과를 DOM에 씁니다. 격리 세계에서는 메인 세계의 전역을 볼 수
  // 없지만 DOM은 공유합니다.
  const el = document.createElement("div");
  el.id = "결과";
  el.textContent = JSON.stringify(out);
  document.body.appendChild(el);
})();
</script></body></html>`

func profileServer(t *testing.T) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(profilePage))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// measureProfile은 프로필 하나로 한 번 방문해 상태를 읽습니다.
func measureProfile(t *testing.T, url, profile string) (map[string]any, error) {
	t.Helper()

	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	s, err := Open(ctx, Options{Headless: true, UserDataDir: profile})
	if err != nil {
		return nil, err
	}
	defer s.Close()

	if err := s.Navigate(ctx, url); err != nil {
		return nil, err
	}
	if err := s.WaitFor(ctx, "#t"); err != nil {
		return nil, err
	}

	// 비동기 측정이 끝나면 DOM에 결과가 붙습니다.
	if err := s.WaitFor(ctx, "#결과"); err != nil {
		return nil, err
	}
	raw, err := s.Text(ctx, "#결과")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return nil, fmt.Errorf("결과 파싱 %q: %w", raw, err)
	}
	return out, nil
}

func showProfile(t *testing.T, label string, m map[string]any) {
	t.Helper()
	t.Logf("── %s ──", label)
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		t.Logf("   %-18s %v", k, m[k])
	}
}

// TestFreshProfileLeavesNoTraces는 임시 프로필이 매번 완전히 비어 있는지
// 확인합니다.
//
// 재현성에는 이것이 맞습니다. 다만 진짜 사람의 브라우저는 이렇지 않다는
// 것도 사실이라, 무엇을 얻고 무엇을 잃는지 숫자로 남겨 둡니다.
func TestFreshProfileLeavesNoTraces(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	url := profileServer(t)

	for i := range 2 {
		m, err := measureProfile(t, url, "")
		if err != nil {
			t.Fatalf("새 프로필 %d회차: %v", i+1, err)
		}
		showProfile(t, fmt.Sprintf("새 임시 프로필 %d회차", i+1), m)

		for _, k := range []string{"localStorageKeys", "cookieCount", "indexedDBCount"} {
			if v, ok := m[k].(float64); ok && v != 0 {
				t.Errorf("%d회차 %s = %v — 임시 프로필에 흔적이 남았습니다", i+1, k, v)
			}
		}
	}
}

// TestPersistentProfileKeepsTraces는 고정 프로필에 흔적이 쌓이는지
// 확인합니다.
//
// 매번 완전히 처음인 방문자는 그 자체로 눈에 띕니다. 다만 쌓이는 것과
// 안 쌓이는 것이 있습니다 — 세션 쿠키는 브라우저를 닫으면 지워지는 것이
// 정상이라 여기서 확인하지 않습니다.
func TestPersistentProfileKeepsTraces(t *testing.T) {
	if testing.Short() {
		t.Skip("실제 브라우저를 기동하므로 -short에서는 건너뜁니다")
	}
	url := profileServer(t)
	dir := filepath.Join(t.TempDir(), "프로필")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}

	first, err := measureProfile(t, url, dir)
	if err != nil {
		t.Fatalf("1회차: %v", err)
	}
	showProfile(t, "고정 프로필 1회차", first)

	second, err := measureProfile(t, url, dir)
	if err != nil {
		t.Fatalf("2회차 — 프로필 재사용이 안 됩니다: %v", err)
	}
	showProfile(t, "고정 프로필 2회차", second)

	// 못 쓴 것과 안 남은 것은 고칠 곳이 다릅니다. 쓰기 자체가 실패했으면
	// 그것부터 말해야 합니다.
	if w, ok := first["indexedDBWritten"]; !ok || w != true {
		t.Fatalf("1회차에 IndexedDB를 쓰지 못했습니다: %v", w)
	}

	// 1회차에 남긴 것이 2회차에 보여야 합니다.
	for _, k := range []string{"localStorageKeys", "indexedDBCount"} {
		before, _ := first[k].(float64)
		after, _ := second[k].(float64)
		if before != 0 {
			t.Errorf("1회차 %s = %v, want 0 (새 프로필이어야 함)", k, before)
		}
		if after == 0 {
			t.Errorf("2회차 %s = 0 — 흔적이 안 남았습니다", k)
		}
	}
}
