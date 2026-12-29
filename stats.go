package main

import (
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

const statsPath = "/_ctxwire/stats"
const historyLimit = 32

type requestRow struct {
	At                                time.Time
	Path, Mode                        string
	Status                            int
	Raw, Framed, HeaderMS, DurationMS int64
}
type cacheStats struct {
	Used, Quota             int64
	Blocks                  int
	Hits, Misses, Evictions uint64
}
type snapshot struct {
	Role        string
	LastAttempt time.Time
	LastHTTP    int
	Uptime      int64
	Active      int
	Completed   uint64
	Raw, Framed int64
	Cache       *cacheStats
	Recent      []requestRow
}
type metrics struct {
	sync.Mutex
	start  time.Time
	totals snapshot
}

func (m *metrics) finish(row requestRow) {
	row.DurationMS = time.Since(row.At).Milliseconds()
	m.Lock()
	defer m.Unlock()
	s := &m.totals
	s.Completed++
	s.Raw += row.Raw
	s.Framed += row.Framed
	if len(s.Recent) == historyLimit {
		s.Recent = s.Recent[:historyLimit-1]
	}
	s.Recent = append(s.Recent, requestRow{})
	copy(s.Recent[1:], s.Recent)
	s.Recent[0] = row
}

func (p *proxy) stats(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodGet {
		w.WriteHeader(405)
		return
	}
	s, ok := p.snapshot()
	if !ok {
		w.WriteHeader(503)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(s)
}

func (p *proxy) snapshot() (snapshot, bool) {
	m := &p.metrics
	m.Lock()
	s := m.totals
	s.Recent = append([]requestRow(nil), s.Recent...)
	m.Unlock()
	s.Uptime = int64(time.Since(m.start) / time.Second)
	s.Active = len(p.slots)
	s.Role = "client"
	if c := p.disk; c != nil {
		s.Role = "server"
		// Never queue observers behind a batch of filesystem writes.
		if !c.TryLock() {
			return snapshot{}, false
		}
		s.Cache = &cacheStats{Used: c.total, Quota: c.limit, Blocks: len(c.index), Hits: c.hits, Misses: c.misses, Evictions: c.evictions}
		c.Unlock()
	}
	return s, true
}

func frameMode(frame []byte) string {
	if len(frame) > 36 {
		switch frame[36] {
		case 0:
			return "full"
		case 1:
			return "delta"
		}
	}
	return "-"
}

func endpoint(path string) string {
	switch path {
	case "/v1/chat/completions":
		return "/v1/chat/completions"
	case "/v1/responses":
		return "/v1/responses"
	case "/v1/messages":
		return "/v1/messages"
	}
	return ""
}
