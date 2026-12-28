package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

var token = strings.Repeat("x", 40)

func testCache(t *testing.T, dir string) *cache {
	t.Helper()
	os.Chmod(dir, 0700)
	c, e := openCache(dir, 1<<30)
	if e != nil {
		t.Fatal(e)
	}
	return c
}
func serve(t *testing.T, h http.Handler) string {
	s := httptest.NewServer(h)
	t.Cleanup(s.Close)
	return s.URL
}
func post(t *testing.T, url, identity string, b []byte) *http.Response {
	t.Helper()
	r, e := http.NewRequest("POST", url, bytes.NewReader(b))
	if e != nil {
		t.Fatal(e)
	}
	r.Header.Set("Authorization", identity)
	r.Header.Set("Connection", "X-Hop")
	r.Header.Set("X-Hop", "drop")
	res, e := http.DefaultClient.Do(r)
	if e != nil {
		t.Fatal(e)
	}
	return res
}
func synthetic(seed int) []byte {
	var b bytes.Buffer
	b.WriteString(`{"input":"`)
	for i := 0; i < 65536; i++ {
		fmt.Fprintf(&b, "%x", sha256.Sum256([]byte(fmt.Sprint(seed, "/", i))))
	}
	b.WriteString(`"}`)
	return b.Bytes()
}
func TestTraffic(t *testing.T) {
	known := map[digest]bool{}
	a, b := synthetic(0), synthetic(1)
	for i, v := range [][]byte{a, b, bytes.Replace(a, a[50000:50020], []byte("edit"), 1), append(b, ' '), a} {
		z := pack(v, nil)
		d := pack(v, func(id digest) bool { return known[id] })
		t.Logf("request %d raw=%d zstd=%d full=%d selected=%d", i, len(v), len(z)-37, len(z), len(d))
		if i >= 2 && len(d) > len(z)/10 {
			t.Fatal("poor reuse")
		}
		chunks(v, func(id digest, _ []byte) { known[id] = true })
	}
}
func TestProxy(t *testing.T) {
	var calls, attempts atomic.Int32
	origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if r.Header.Get(auth) != "" || r.Header.Get("X-Hop") != "" || r.URL.RawQuery != "a=%2F" || r.Header.Get("Authorization") == "" {
			t.Error("headers/query")
		}
		w.Header().Set(result, "miss")
		w.Header().Set("X-Origin", "yes")
		w.WriteHeader(409)
		io.Copy(w, r.Body)
	}))
	dir := t.TempDir()
	server := newProxy(origin, token, testCache(t, dir))
	tunnel := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { attempts.Add(1); server.ServeHTTP(w, r) }))
	client := newProxy(tunnel, token, nil)
	base := serve(t, client)
	check := func(path, user string, b []byte) {
		res := post(t, base+path+"?a=%2F", user, b)
		defer res.Body.Close()
		out, e := io.ReadAll(res.Body)
		if e != nil || res.StatusCode != 409 || res.Header.Get(result) != "" || res.Header.Get("X-Origin") != "yes" || !bytes.Equal(out, b) {
			t.Errorf("response %d %v", res.StatusCode, e)
		}
	}
	a := synthetic(2)[:256<<10]
	check("/v1/messages", "alice", a)
	server.disk = testCache(t, dir)
	check("/v1/responses", "alice", a)
	if attempts.Load() != 2 {
		t.Fatal("restart miss")
	}
	server.disk.limit = 65536
	server.disk.prune()
	check("/v1/chat/completions", "alice", a)
	if attempts.Load() != 4 || calls.Load() != 3 {
		t.Fatal("retry count", attempts.Load(), calls.Load())
	}
	server.disk.limit = 1 << 30
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			b := append(bytes.Clone(a[i*20000:]), a[:i*20000]...)
			check("/v1/messages", fmt.Sprint(i), b)
		})
	}
	wg.Wait()
	if calls.Load() != 7 || attempts.Load() != 8 {
		t.Fatal("duplicate")
	}
	if server.scope(http.Header{"Authorization": {"alice"}}) == server.scope(http.Header{"Authorization": {"bob"}}) {
		t.Fatal("scope")
	}
}
func TestInvalid(t *testing.T) {
	var calls atomic.Int32
	origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1) }))
	s := newProxy(origin, token, testCache(t, t.TempDir()))
	b := pack([]byte("abc"), nil)
	bad := bytes.Clone(b)
	bad[4] ^= 1
	short := bytes.Clone(b)
	short[3] = 1
	for _, v := range [][]byte{nil, b[:5], bad, short, append(b, 1), bytes.Repeat([]byte{255}, 50)} {
		r := httptest.NewRequest("POST", "/v1/messages", bytes.NewReader(v))
		r.Header.Set(auth, token)
		w := httptest.NewRecorder()
		s.ServeHTTP(w, r)
		if w.Code != 400 {
			t.Error(w.Code)
		}
	}
	if calls.Load() != 0 {
		t.Fatal("invalid dispatch")
	}
	c := s.disk
	c.save(digest{}, b)
	id := sha256.Sum256(b)
	os.WriteFile(filepath.Join(c.dir, key(digest{}, id)), []byte("bad"), 0600)
	if c.get(digest{}, id) != nil {
		t.Fatal("corrupt")
	}
}
func TestStream(t *testing.T) {
	done := make(chan struct{})
	origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: 1\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-r.Context().Done():
			close(done)
		case <-time.After(5 * time.Second):
		}
	}))
	server := serve(t, newProxy(origin, token, testCache(t, t.TempDir())))
	client := serve(t, newProxy(server, token, nil))
	res := post(t, client+"/v1/messages", "alice", []byte("{}"))
	buf := make([]byte, 9)
	_, e := io.ReadFull(res.Body, buf)
	res.Body.Close()
	if e != nil || string(buf) != "data: 1\n\n" {
		t.Fatal(e)
	}
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("stream buffered or cancellation lost")
	}
}

func TestNoReplay(t *testing.T) {
	var calls atomic.Int32
	origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.ReadAll(r.Body)
		calls.Add(1)
		panic(http.ErrAbortHandler)
	}))
	server := serve(t, newProxy(origin, token, testCache(t, t.TempDir())))
	client := serve(t, newProxy(server, token, nil))
	res := post(t, client+"/v1/messages", "alice", []byte("{}"))
	res.Body.Close()
	if res.StatusCode != 502 || calls.Load() != 1 {
		t.Fatal("ambiguous failure replayed")
	}
}
func TestBounds(t *testing.T) {
	data := synthetic(3)
	chunks(data, func(id digest, b []byte) {
		if len(b) > maxChunk || sha256.Sum256(b) != id {
			t.Fatal("chunk")
		}
	})
	out, e := unpack(pack(data, nil), nil)
	if e != nil || !bytes.Equal(out, data) {
		t.Fatal("full roundtrip")
	}
	s := newProxy("http://127.0.0.1", token, testCache(t, t.TempDir()))
	w := httptest.NewRecorder()
	s.ServeHTTP(w, httptest.NewRequest("POST", "/v1/messages", nil))
	if w.Code != 401 {
		t.Fatal("auth")
	}
}
