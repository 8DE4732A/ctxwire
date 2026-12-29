package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

// Synthetic opaque values exercise transport fidelity, not provider validation.
func TestProviderFidelity(t *testing.T) {
	padding := string(synthetic(7)[10 : 256<<10])
	for _, tc := range []struct{ name, path, body, event string }{
		{"DeepSeek", "/external/cline/v1/chat/completions", `"messages":[{"role":"assistant","reasoning_content":"mock\\ntrace","tool_calls":[{"id":"fake","type":"function","function":{"name":"test","arguments":"{}"}}]}],"unknown":{"value":1.00}`, `{"choices":[{"delta":{"reasoning_content":"fake","tool_calls":[],"unknown":true}}]}`},
		{"Anthropic", "/external/direct/claudecode/v1/messages", `"messages":[{"role":"assistant","content":[{"type":"thinking","thinking":"synthetic","signature":"fake=="}]}]`, `{"type":"content_block_delta","delta":{"type":"signature_delta","signature":"fake=="}}`},
		{"Responses", "/external/codex/v1/responses", `"input":[{"type":"reasoning","encrypted_content":"mock+/==","summary":[]}]`, `{"type":"response.output_item.done","item":{"type":"reasoning","encrypted_content":"mock+/=="}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			base := []byte(`{ "stream":true, "synthetic":"` + padding + `", ` + tc.body + ` }`)
			if !json.Valid(base) {
				t.Fatal("invalid synthetic fixture")
			}
			edited := append(bytes.Clone(base), '\n')
			first := []byte("data: " + tc.event + "\r\n\r\n")
			last := []byte(": synthetic end\n\n")
			release := make(chan struct{})
			var calls atomic.Int32
			const prefix = "/xxxxxxx/team%20%2B%20one"
			const query = "?repeat=a+b&repeat=%2f%2F&blank=&flag"
			origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := calls.Add(1)
				want := base
				if n >= 3 {
					want = edited
				}
				got, e := io.ReadAll(r.Body)
				if e != nil || !bytes.Equal(got, want) || r.RequestURI != prefix+tc.path+query || r.Header.Get("Authorization") != "synthetic" || r.Header.Get(auth) != "" {
					t.Error("request changed")
				}
				w.Header().Set("Content-Type", "text/event-stream")
				w.Write(first)
				w.(http.Flusher).Flush()
				select {
				case <-release:
				case <-r.Context().Done():
					return
				case <-time.After(5 * time.Second):
					t.Error("first event buffered")
					return
				}
				w.Write(last)
			}))
			c := testCache(t, t.TempDir())
			server := newProxy(origin+prefix+"/v1/", token, c)
			client := newProxy(serve(t, server), token, nil)
			url := serve(t, client) + tc.path + query
			for i, mode := range []string{"full", "delta", "delta", "retry"} {
				if mode == "retry" {
					c.Lock()
					limit := c.limit
					c.limit = 0
					err := c.prune()
					c.limit = limit
					c.Unlock()
					if err != nil {
						t.Fatal(err)
					}
				}
				body := base
				if i >= 2 {
					body = edited
				}
				res := post(t, url, "synthetic", body)
				defer res.Body.Close()
				got := make([]byte, len(first))
				if _, err := io.ReadFull(res.Body, got); err != nil || !bytes.Equal(got, first) {
					t.Fatal("first event changed")
				}
				select {
				case release <- struct{}{}:
				case <-time.After(5 * time.Second):
					t.Fatal("flush failed")
				}
				tail, err := io.ReadAll(res.Body)
				res.Body.Close()
				if err != nil || !bytes.Equal(tail, last) || res.StatusCode != 200 || res.Header.Get("Content-Type") != "text/event-stream" {
					t.Fatal("stream changed")
				}
				s, _ := client.snapshot()
				if len(s.Recent) != i+1 || s.Recent[0].Mode != mode {
					t.Fatalf("expected %s", mode)
				}
			}
			s, ok := server.snapshot()
			if !ok || calls.Load() != 4 || s.Completed != 5 || s.Cache.Misses != 1 || s.Recent[1].Status != 409 {
				t.Fatal("unexpected retry or dispatch count")
			}
		})
	}
}
