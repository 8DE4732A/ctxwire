package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestStatsAuth(t *testing.T) {
	for _, disk := range []*cache{nil, testCache(t, t.TempDir())} {
		p := newProxy("http://127.0.0.1", token, disk)
		for _, tc := range []struct {
			method, key string
			code        int
		}{
			{"GET", "", 401}, {"GET", "wrong", 401}, {"POST", token, 405}, {"GET", token, 200},
		} {
			r := httptest.NewRequest(tc.method, statsPath, nil)
			r.Header.Set(auth, tc.key)
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != tc.code || w.Code == 200 && w.Header().Get("Cache-Control") != "no-store" {
				t.Fatal(w.Code)
			}
		}
	}
}

func TestStatsStream(t *testing.T) {
	var calls atomic.Int32
	release := make(chan struct{})
	origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		io.Copy(io.Discard, r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: ok\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	server := serve(t, newProxy(origin, token, testCache(t, t.TempDir())))
	client := serve(t, newProxy(server, token, nil))
	b := synthetic(4)[:128<<10]
	for i := range 2 {
		r, _ := http.NewRequest("POST", client+"/v1/messages?hidden-query", bytes.NewReader(b))
		r.Header.Set("Cookie", "hidden-cookie")
		r.Header.Set("X-Api-Key", "hidden-key")
		res, e := http.DefaultClient.Do(r)
		if e != nil {
			t.Fatal(e)
		}
		defer res.Body.Close()
		if _, e = io.ReadFull(res.Body, make([]byte, 10)); e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			for role, url := range map[string]string{"client": client, "server": server} {
				s, problem := poll(context.Background(), url, role, token)
				if problem != "" || s.Active != 1 || s.Completed != 0 {
					t.Fatal(problem, s)
				}
			}
			close(release)
		}
		io.Copy(io.Discard, res.Body)
	}
	if calls.Load() != 2 {
		t.Fatal("unexpected gateway dispatch")
	}
	var framed int64
	for role, url := range map[string]string{"client": client, "server": server} {
		s, problem := poll(context.Background(), url, role, token)
		if problem != "" || s.Completed != 2 || s.Raw != int64(2*len(b)) || s.Recent[0].Mode != "delta" || s.Recent[1].Mode != "full" || s.Recent[0].Status != 200 || s.Framed <= 0 {
			t.Fatal(problem, s)
		}
		if framed != 0 && s.Framed != framed {
			t.Fatal("frame accounting")
		}
		framed = s.Framed
		if role == "server" && (s.Cache.Hits == 0 || s.Cache.Used == 0) {
			t.Fatal("cache stats")
		}
		data, _ := json.Marshal(s)
		for _, secret := range []string{"hidden", token, string(b[25:65])} {
			if bytes.Contains(data, []byte(secret)) {
				t.Fatal("sensitive data")
			}
		}
	}
}

func TestStatsConcurrent(t *testing.T) {
	p := newProxy("http://127.0.0.1", token, nil)
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 50 {
				p.metrics.finish(requestRow{At: time.Now(), Raw: 100, Framed: 40})
				w := httptest.NewRecorder()
				p.stats(w, httptest.NewRequest("GET", statsPath, nil))
				if w.Code != 200 {
					t.Error(w.Code)
				}
			}
		})
	}
	wg.Wait()
	s := p.metrics.totals
	if s.Completed != 200 || s.Raw != 20000 || s.Framed != 8000 || len(s.Recent) != historyLimit {
		t.Fatal("bounds")
	}
}

func TestPanel(t *testing.T) {
	for _, origin := range []string{"http://example.org", "http://127.0.0.1/path", "http://foo@127.0.0.1", "http://127.0.0.1?q"} {
		if localOrigin(origin) {
			t.Fatal(origin)
		}
	}
	if !localOrigin("http://[::1]:8788") {
		t.Fatal("ipv6")
	}
	now := time.Now()
	p := panel{role: "server", pending: true}
	u := update{data: snapshot{Raw: 200, Framed: 50, Cache: &cacheStats{Used: 1 << 29, Quota: 1 << 30}, Recent: []requestRow{{At: now, Path: "/v1/messages", Mode: "delta"}}}}
	p.apply(u, now)
	for _, v := range []string{"LIVE", "512.0 MiB / 1.0 GiB", "50.0%", "75.0%", "/v1/messages", "delta"} {
		if !strings.Contains(p.view(now, 1), v) {
			t.Fatal(v, p.view(now, 1))
		}
	}
	if !strings.Contains(p.view(now.Add(4*time.Second), 1), "STALE") {
		t.Fatal("age")
	}
	p.apply(update{problem: "offline"}, now)
	if p.pending || !strings.Contains(p.view(now, 1), "STALE offline") {
		t.Fatal("offline")
	}
	p.apply(u, now)
	if !strings.Contains(p.view(now, 1), "LIVE") || savings(0, 0) != "-" {
		t.Fatal("reconnect")
	}
}
func TestPollLimits(t *testing.T) {
	for _, body := range []string{strings.Repeat(" ", 33000), `{"Role":"client","Recent":[{"Path":"/v1/messages","Mode":"\u001b"}]}`} {
		url := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, body) }))
		if _, problem := poll(context.Background(), url, "client", token); problem == "" {
			t.Fatal("unsafe response")
		}
	}
}

func TestCacheCounters(t *testing.T) {
	c := testCache(t, t.TempDir())
	c.limit = maxChunk
	if !c.save(digest{}, synthetic(5)[:maxChunk*3]) {
		t.Fatal("save")
	}
	c.get(digest{}, digest{})
	if c.evictions == 0 || c.misses != 1 || c.hits != 0 || c.total > maxChunk {
		t.Fatal("cache counters")
	}
	if savings(100000, 1) != ">99.9%" || percent(0.01) != "<0.1%" {
		t.Fatal("percentage rounding")
	}
}
