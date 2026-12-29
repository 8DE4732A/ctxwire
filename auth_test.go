package main

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOptionalToken(t *testing.T) {
	for _, bad := range []string{"short", strings.Repeat(" ", 40), token + " ", token + "\n", token + " x", token + "\t", token + "é"} {
		if validToken(bad) {
			t.Error("accepted invalid secret")
		}
	}
	if !validToken("") || !validToken(strings.Repeat("a", 32)) {
		t.Fatal("rejected valid mode")
	}
	for _, v := range []string{"", token} {
		h := http.Header{}
		h.Add(auth, v)
		h.Add(auth, v)
		if authorized(h, v) {
			t.Fatal("accepted duplicate credentials")
		}
	}
}
func TestAuthMatrix(t *testing.T) {
	wrong := strings.Repeat("y", 40)
	for _, tc := range []struct {
		name, client, server string
		status               int
	}{
		{"off", "", "", 200}, {"on", token, token, 200}, {"unexpected", token, "", 401}, {"missing", "", token, 401}, {"wrong", wrong, token, 401},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			body := []byte(" { \"synthetic\" : true }\n")
			origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				got, e := io.ReadAll(r.Body)
				if e != nil || !bytes.Equal(got, body) || r.Header.Get("Authorization") != "Bearer synthetic" || r.Header.Get("X-Api-Key") != "fake" || r.Header.Values(auth) != nil {
					t.Error("gateway request changed")
				}
				w.Write(got)
			}))
			server := newProxy(origin, tc.server, testCache(t, t.TempDir()))
			tunnel := serve(t, server)
			client := newProxy(tunnel, tc.client, nil)
			local := serve(t, client)
			for _, node := range []struct{ role, url, key string }{{"server", tunnel, tc.server}, {"client", local, tc.client}} {
				for _, key := range []string{"", token, wrong} {
					_, problem := poll(context.Background(), node.url, node.role, key)
					if (key == node.key && problem != "") || (key != node.key && problem != "HTTP 401") {
						t.Fatalf("%s stats: %s", node.role, problem)
					}
				}
			}
			r, _ := http.NewRequest("POST", local+"/v1/messages", bytes.NewReader(body))
			r.Header.Set("Authorization", "Bearer synthetic")
			r.Header.Set("X-Api-Key", "fake")
			r.Header.Set(auth, "agent-supplied")
			res, e := http.DefaultClient.Do(r)
			if e != nil {
				t.Fatal(e)
			}
			defer res.Body.Close()
			got, e := io.ReadAll(res.Body)
			if e != nil || res.StatusCode != tc.status {
				t.Fatal(res.StatusCode, e)
			}
			if tc.status == 200 {
				if calls.Load() != 1 || !bytes.Equal(got, body) {
					t.Fatal("bad dispatch")
				}
			} else if calls.Load() != 0 {
				t.Fatal("unauthorized dispatch")
			}
			if server.scope(http.Header{"X-Api-Key": {"a"}}) == server.scope(http.Header{"X-Api-Key": {"b"}}) {
				t.Fatal("shared credential scope")
			}
		})
	}
}
