package engine

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nhtakb53/unkongnown/cdp"
)

// 남의 사이트에서 세션 축 재기.
//
// # 왜 필요한가
//
// 세션 축 계측(internal/session)은 우리 서버가 요청을 기록합니다. 남의
// 사이트에는 쓸 수 없습니다.
//
// 그런데 정작 재고 싶은 것은 남의 사이트입니다. 페이지가 멀쩡히 뜨는데도
// 뒤에서 봇으로 표시되는 경우가 있는데, 본문만 봐서는 알 수 없습니다.
// 탐지 스크립트가 어딘가로 결과를 보내고 있으면 그것은 *나가는 요청*에만
// 보입니다.
//
// Network 도메인은 3층 프로브에 걸리지 않습니다(실측). 그래서 브라우저
// 쪽에서 오가는 것을 그대로 볼 수 있습니다.
//
// # 서버 쪽 계측과 무엇이 다른가
//
// 연결 재사용을 직접 알 수 있습니다. Network.responseReceived가
// connectionId와 connectionReused를 실어 줍니다 — 서버 쪽에서는 추측해야
// 했던 것입니다. 대신 우리가 못 보는 것도 있습니다. 브라우저가 캐시에서
// 꺼낸 것은 요청으로 나가지 않습니다.

// NetEntry는 오간 요청 하나입니다.
type NetEntry struct {
	// At은 요청이 나간 시각입니다.
	At time.Time `json:"at"`
	// URL과 Method는 무엇을 요청했는지입니다.
	URL    string `json:"url"`
	Method string `json:"method"`
	// Type은 브라우저가 분류한 용도입니다
	// (Document, Stylesheet, Script, Image, XHR, Fetch, Ping...).
	Type string `json:"type"`

	// Status는 응답 코드입니다. 응답이 없었으면 0입니다.
	Status int `json:"status"`
	// Protocol은 "h2", "http/1.1" 등입니다.
	Protocol string `json:"protocol,omitempty"`

	// ConnectionID는 이 요청이 탄 연결입니다.
	ConnectionID int `json:"connection_id"`
	// ConnectionReused는 기존 연결을 돌려썼는지입니다.
	ConnectionReused bool `json:"connection_reused"`
	// FromCache가 참이면 네트워크에 안 나가고 캐시에서 나왔습니다.
	FromCache bool `json:"from_cache,omitempty"`

	// Failed는 요청이 실패했을 때의 사유입니다.
	Failed string `json:"failed,omitempty"`
}

// Host는 요청의 호스트입니다. 서드파티를 가려낼 때 씁니다.
func (e NetEntry) Host() string {
	s := e.URL
	if i := strings.Index(s, "://"); i >= 0 {
		s = s[i+3:]
	}
	if i := strings.IndexAny(s, "/?#"); i >= 0 {
		s = s[:i]
	}
	return s
}

// NetLog는 브라우저가 주고받은 것을 기록합니다.
type NetLog struct {
	mu      sync.Mutex
	byID    map[string]*NetEntry
	order   []string
	stopped bool

	unsub func()
	done  chan struct{}
}

// WatchNetwork는 이 세션이 주고받는 요청을 기록하기 시작합니다.
//
// 남의 사이트에서도 씁니다. Network 도메인은 3층 프로브에 걸리지
// 않습니다(실측).
//
//	log, err := s.WatchNetwork(ctx)
//	defer log.Stop()
//	s.Navigate(ctx, "https://example.com/")
//	entries := log.Entries()
func (s *Session) WatchNetwork(ctx context.Context) (*NetLog, error) {
	ctx, cancel := s.withTimeout(ctx)
	defer cancel()

	events, unsub := s.conn.Subscribe(
		"Network.requestWillBeSent",
		"Network.responseReceived",
		"Network.loadingFailed",
	)

	if err := s.conn.Call(ctx, s.sessionID, "Network.enable", nil, nil); err != nil {
		unsub()
		return nil, err
	}

	l := &NetLog{
		byID:  map[string]*NetEntry{},
		unsub: unsub,
		done:  make(chan struct{}),
	}
	go l.consume(events)
	return l, nil
}

func (l *NetLog) consume(events <-chan cdp.Event) {
	defer close(l.done)
	for ev := range events {
		switch ev.Method {
		case "Network.requestWillBeSent":
			l.onRequest(ev.Params)
		case "Network.responseReceived":
			l.onResponse(ev.Params)
		case "Network.loadingFailed":
			l.onFailed(ev.Params)
		}
	}
}

func (l *NetLog) onRequest(raw json.RawMessage) {
	var p struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		Request   struct {
			URL    string `json:"url"`
			Method string `json:"method"`
		} `json:"request"`
	}
	if json.Unmarshal(raw, &p) != nil || p.RequestID == "" {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stopped {
		return
	}
	// 리다이렉트는 같은 requestId로 다시 옵니다. 첫 것을 남깁니다 —
	// 흐름을 보려는 것이지 최종 결과만 보려는 것이 아닙니다.
	if _, dup := l.byID[p.RequestID]; dup {
		return
	}
	l.byID[p.RequestID] = &NetEntry{
		At:     time.Now(),
		URL:    p.Request.URL,
		Method: p.Request.Method,
		Type:   p.Type,
	}
	l.order = append(l.order, p.RequestID)
}

func (l *NetLog) onResponse(raw json.RawMessage) {
	var p struct {
		RequestID string `json:"requestId"`
		Response  struct {
			Status           int    `json:"status"`
			Protocol         string `json:"protocol"`
			ConnectionID     int    `json:"connectionId"`
			ConnectionReused bool   `json:"connectionReused"`
			FromDiskCache    bool   `json:"fromDiskCache"`
			FromServiceWork  bool   `json:"fromServiceWorker"`
		} `json:"response"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	e := l.byID[p.RequestID]
	if e == nil {
		return
	}
	e.Status = p.Response.Status
	e.Protocol = p.Response.Protocol
	e.ConnectionID = p.Response.ConnectionID
	e.ConnectionReused = p.Response.ConnectionReused
	e.FromCache = p.Response.FromDiskCache || p.Response.FromServiceWork
}

func (l *NetLog) onFailed(raw json.RawMessage) {
	var p struct {
		RequestID string `json:"requestId"`
		ErrorText string `json:"errorText"`
		Canceled  bool   `json:"canceled"`
	}
	if json.Unmarshal(raw, &p) != nil {
		return
	}

	l.mu.Lock()
	defer l.mu.Unlock()
	if e := l.byID[p.RequestID]; e != nil {
		e.Failed = p.ErrorText
		if p.Canceled && e.Failed == "" {
			e.Failed = "canceled"
		}
	}
}

// Entries는 기록을 요청 순서대로 돌려줍니다.
func (l *NetLog) Entries() []NetEntry {
	l.mu.Lock()
	defer l.mu.Unlock()

	out := make([]NetEntry, 0, len(l.order))
	for _, id := range l.order {
		if e := l.byID[id]; e != nil {
			out = append(out, *e)
		}
	}
	return out
}

// Stop은 기록을 멈춥니다. 두 번 불러도 됩니다.
func (l *NetLog) Stop() {
	l.mu.Lock()
	if l.stopped {
		l.mu.Unlock()
		return
	}
	l.stopped = true
	l.mu.Unlock()

	l.unsub()
	<-l.done
}

// NetSummary는 기록을 세션 축 관점으로 요약한 것입니다.
type NetSummary struct {
	Requests    int            `json:"requests"`
	DurationMS  float64        `json:"duration_ms"`
	Connections int            `json:"connections"`
	ReqsPerConn float64        `json:"reqs_per_conn"`
	Reused      int            `json:"reused"`
	FromCache   int            `json:"from_cache"`
	Failed      int            `json:"failed"`
	Types       map[string]int `json:"types"`
	Protocols   map[string]int `json:"protocols"`
	Statuses    map[int]int    `json:"statuses"`
	Hosts       map[string]int `json:"hosts"`
}

// SummarizeNet은 기록을 요약합니다.
func SummarizeNet(entries []NetEntry) NetSummary {
	s := NetSummary{
		Types:     map[string]int{},
		Protocols: map[string]int{},
		Statuses:  map[int]int{},
		Hosts:     map[string]int{},
	}
	if len(entries) == 0 {
		return s
	}

	sorted := append([]NetEntry(nil), entries...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].At.Before(sorted[j].At) })

	s.Requests = len(sorted)
	s.DurationMS = float64(sorted[len(sorted)-1].At.Sub(sorted[0].At)) / float64(time.Millisecond)

	conns := map[int]bool{}
	for _, e := range sorted {
		s.Types[orUnknown(e.Type)]++
		s.Hosts[e.Host()]++
		if e.Protocol != "" {
			s.Protocols[e.Protocol]++
		}
		if e.Status != 0 {
			s.Statuses[e.Status]++
		}
		if e.Failed != "" {
			s.Failed++
		}
		if e.FromCache {
			s.FromCache++
			continue // 캐시에서 나온 것은 연결을 쓰지 않았습니다.
		}
		if e.ConnectionReused {
			s.Reused++
		}
		if e.ConnectionID != 0 {
			conns[e.ConnectionID] = true
		}
	}

	s.Connections = len(conns)
	if s.Connections > 0 {
		network := s.Requests - s.FromCache
		s.ReqsPerConn = float64(network) / float64(s.Connections)
	}
	return s
}

func orUnknown(s string) string {
	if s == "" {
		return "(없음)"
	}
	return s
}
