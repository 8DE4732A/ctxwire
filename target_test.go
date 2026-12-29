package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
)

func TestGatewayPrefix(t *testing.T) {
	for prefix, want := range map[string]string{
		"": "", "/": "", "/v1": "", "/v1/": "",
		"/xxxxxxx/yyyyg": "/xxxxxxx/yyyyg", "/team/": "/team", "/team/v1": "/team", "/team/v1/": "/team",
		"/team/v10": "/team/v10", "/V1": "/V1", "/a/v1/b": "/a/v1/b", "/v1/v1": "/v1",
		"/a%20b/%7euser/%76%31": "/a%20b/%7euser",
	} {
		t.Run(prefix, func(t *testing.T) {
			const query = "?a=%2F&b=+&b=%20&next=https://elsewhere.example/path"
			origin := serve(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, e := io.ReadAll(r.Body)
				if r.Method != "POST" || r.Host != r.Context().Value(http.LocalAddrContextKey).(net.Addr).String() || r.RequestURI != want+"/v1/chat/completions"+query || e != nil || string(body) != "original" || r.Header.Get("X-Test") != "kept" {
					t.Error("upstream changed", r.RequestURI)
				}
				w.WriteHeader(201)
			}))
			p := newProxy(origin+prefix, token, testCache(t, t.TempDir()))
			r := httptest.NewRequest("POST", "/v1/chat/completions"+query, bytes.NewReader(pack([]byte("original"), nil)))
			r.Host = "elsewhere.example"
			r.Header.Set(auth, token)
			r.Header.Set("X-Test", "kept")
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != 201 {
				t.Fatal(w.Code)
			}
		})
	}
}

func TestInvalidTargets(t *testing.T) {
	for _, s := range []string{"https://user:pass@host/path", "http://example.com:65536/base", "http://example.com:/", "ftp://example.com", "//host", "https:///base"} {
		if _, e := parseTarget(s, true); e == nil {
			t.Error(s)
		}
	}
	for _, s := range []string{"/?", "/#", "/a?x=1", "/a#x", "/a/b//", "//host", "/a/./b", "/..", "/%2e.", "/a/%2F/b", "/a%5cb", "/a\\b", "/%252e%252e", "/%00", "/%ff", "/%xy", "/..;x", "/%23", "/%3F"} {
		if _, e := parseTarget("https://gateway.example"+s, true); e == nil {
			t.Error(s)
		}
	}
	if _, e := parseTarget("https://gateway.example/team", false); e == nil {
		t.Error("client accepted prefix")
	}
}
func TestRouteCannotEscapePrefix(t *testing.T) {
	var calls atomic.Int32
	origin := serve(t, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { calls.Add(1) }))
	p := newProxy(origin+"/fixed", token, testCache(t, t.TempDir()))
	for _, p := range []*proxy{p, newProxy(origin, token, nil)} {
		for _, route := range []string{"http://other.example/v1/messages", "//other.example/v1/messages", "/v1%2Fmessages", "/a%5Cb", "/a%252fb", "/a%00", "/a%1b", "/a//b", "/%5fctxwire/stats", "/_CTXWIRE/stats/", "/_ctxwire/%73tats", "/a%0d%0a", "/v1/../v1/messages", "/%2e%2e/v1/messages"} {
			r := httptest.NewRequest("POST", route, bytes.NewReader(pack([]byte("abc"), nil)))
			r.Header.Set(auth, token)
			w := httptest.NewRecorder()
			p.ServeHTTP(w, r)
			if w.Code != 400 && w.Code != 404 {
				t.Error(route, w.Code)
			}
		}
	}
	if calls.Load() != 0 {
		t.Fatal("unsafe dispatch")
	}
}
