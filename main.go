package main

import (
	"bytes"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
)

const auth = "Ctxwire-Token"
const result = "Ctxwire-Result"

func validToken(token string) bool {
	if token == "" {
		return true
	}
	if len(token) < 32 {
		return false
	}
	for _, c := range token {
		if c < '!' || c > '~' {
			return false
		}
	}
	return true
}

func authStatus(token string) string {
	if token == "" {
		return "token off"
	}
	return "token on"
}

// Reject mixed modes and ambiguous duplicate headers in both directions.
func authorized(h http.Header, token string) bool {
	values := h.Values(auth)
	if token == "" {
		return len(values) == 0
	}
	return len(values) == 1 && subtle.ConstantTimeCompare([]byte(values[0]), []byte(token)) == 1
}

type proxy struct {
	metrics metrics
	target  *url.URL
	token   string
	disk    *cache
	slots   chan struct{}
	mu      sync.RWMutex
	known   map[string]bool
}

func safePath(u *url.URL) error {
	raw := u.EscapedPath()
	lower := strings.ToLower(raw)
	if strings.Contains(lower, "%2f") || strings.Contains(raw, "//") || strings.ContainsAny(u.Path, "\\%?#;") || !utf8.ValidString(u.Path) || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return errors.New("unsafe or ambiguous gateway path")
	}
	for _, part := range strings.Split(u.Path, "/") {
		if part == "." || part == ".." {
			return errors.New("remove dot segments from the gateway path")
		}
	}
	return nil
}

// parseTarget keeps Path and RawPath aligned without resolving relative URLs.
func parseTarget(target string, server bool) (*url.URL, error) {
	u, err := url.Parse(target)
	if err != nil || u.Hostname() == "" || u.Opaque != "" {
		return nil, errors.New("expected an absolute URL such as http://gateway.example:9000")
	}
	if u.Scheme != "https" && u.Scheme != "http" {
		return nil, errors.New("scheme must be http or https")
	}
	if u.User != nil {
		return nil, errors.New("remove credentials from the URL")
	}
	if strings.ContainsAny(target, "?#") {
		return nil, errors.New("remove the query or fragment from the URL")
	}
	if strings.HasSuffix(u.Host, ":") {
		return nil, errors.New("missing port after colon")
	}
	if u.Port() != "" {
		port, e := strconv.ParseUint(u.Port(), 10, 16)
		if e != nil || port == 0 {
			return nil, errors.New("port must be 1 through 65535")
		}
	}
	raw := u.EscapedPath()
	if !server && raw != "" && raw != "/" {
		return nil, errors.New("client tunnel must use a root URL such as http://localhost:8788")
	}
	if err := safePath(u); err != nil {
		return nil, err
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	raw = strings.TrimSuffix(raw, "/")
	// Keep legacy base normalization independent of the incoming route.
	if strings.HasSuffix(u.Path, "/v1") {
		u.Path = strings.TrimSuffix(u.Path, "/v1")
		raw = raw[:strings.LastIndexByte(raw, '/')]
	}
	u.RawPath = raw
	return u, nil
}

func newProxy(target, token string, disk *cache) *proxy {
	u, err := parseTarget(target, disk != nil)
	if err != nil {
		log.Fatal("invalid -target: ", err)
	}
	return &proxy{metrics: metrics{start: time.Now()}, target: u, token: token, disk: disk, slots: make(chan struct{}, 4), known: make(map[string]bool)}
}

func clean(src http.Header) http.Header {
	h := src.Clone()
	for _, s := range src.Values("Connection") {
		for _, v := range strings.Split(s, ",") {
			h.Del(strings.TrimSpace(v))
		}
	}
	for _, k := range strings.Fields("Connection Proxy-Connection Proxy-Authenticate Proxy-Authorization Keep-Alive Te Trailer Transfer-Encoding Upgrade Expect Content-Length Ctxwire-Token Ctxwire-Result") {
		h.Del(k)
	}
	return h
}
func (p *proxy) scope(h http.Header) digest {
	b, _ := json.Marshal([]any{p.token, p.target.String(), h.Values("Authorization"), h.Values("X-Api-Key"), h.Values("Cookie"), h.Values("Openai-Organization"), h.Values("Openai-Project")})
	return sha256.Sum256(b)
}

// One fresh HTTP/1 connection per dispatch. No redirects or automatic replay.
var transport = &http.Transport{
	DialContext:       (&net.Dialer{Timeout: 10 * time.Second}).DialContext,
	DisableKeepAlives: true, DisableCompression: true,
	TLSHandshakeTimeout: 10 * time.Second, ResponseHeaderTimeout: 5 * time.Minute,
	MaxResponseHeaderBytes: 128 << 10,
}

func (p *proxy) send(r *http.Request, h http.Header, b []byte) (*http.Response, error) {
	// Append both path forms to the fixed origin without resolving a reference.
	u := *p.target
	u.Path += r.URL.Path
	u.RawPath += r.URL.EscapedPath()
	req, err := http.NewRequestWithContext(r.Context(), "POST", u.String(), bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	req.URL.RawQuery = r.URL.RawQuery
	req.URL.ForceQuery = r.URL.ForceQuery
	req.Header = h.Clone()
	req.GetBody = nil
	if p.disk == nil && p.token != "" {
		req.Header.Set(auth, p.token)
	}
	res, err := transport.RoundTrip(req)
	if p.disk == nil && r.Context().Err() == nil {
		p.metrics.Lock()
		p.metrics.totals.LastAttempt = time.Now()
		p.metrics.totals.LastHTTP = 0
		if res != nil {
			p.metrics.totals.LastHTTP = res.StatusCode
		}
		p.metrics.Unlock()
	}
	return res, err
}

func (p *proxy) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if (p.disk != nil || r.URL.Path == statsPath) && !authorized(r.Header, p.token) {
		w.WriteHeader(401)
		return
	}
	u := r.URL
	raw, _, _ := strings.Cut(r.RequestURI, "?")
	if u.IsAbs() || u.Host != "" || u.User != nil || u.Opaque != "" || !strings.HasPrefix(raw, "/") || len(raw) > 4096 || raw != u.EscapedPath() || safePath(u) != nil {
		w.WriteHeader(400)
		return
	}
	if raw == statsPath {
		p.stats(w, r)
		return
	}
	first, _, _ := strings.Cut(strings.TrimPrefix(u.Path, "/"), "/")
	if r.Method != "POST" || strings.EqualFold(first, "_ctxwire") {
		w.WriteHeader(400)
		return
	}
	path := endpoint(u.Path)
	if path == "" {
		path = "custom"
	}
	select {
	case p.slots <- struct{}{}:
		defer func() { <-p.slots }()
	default:
		w.WriteHeader(503)
		return
	}
	row := requestRow{At: time.Now(), Path: path, Mode: "-"}
	defer func() { p.metrics.finish(row) }()
	respond := func(status int) {
		row.Status = status
		row.HeaderMS = time.Since(row.At).Milliseconds()
		w.WriteHeader(status)
	}
	limit := maxBody
	if p.disk != nil {
		limit = maxFrame
	}
	body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, int64(limit)))
	if err != nil {
		respond(413)
		return
	}
	h := clean(r.Header)
	ns := p.scope(h)
	var res *http.Response
	ack := false
	if p.disk != nil {
		row.Framed = int64(len(body))
		row.Mode = frameMode(body)
		body, err = unpack(body, func(id digest) []byte { return p.disk.get(ns, id) })
		if err == missing {
			w.Header().Set(result, "miss")
			respond(409)
			return
		}
		if err != nil {
			respond(400)
			return
		}
		row.Raw = int64(len(body))
		ack = p.disk.save(ns, body)
		res, err = p.send(r, h, body)
	} else {
		row.Raw = int64(len(body))
		frame := pack(body, func(id digest) bool {
			p.mu.RLock()
			defer p.mu.RUnlock()
			return p.known[key(ns, id)]
		})
		row.Mode = frameMode(frame)
		row.Framed = int64(len(frame))
		res, err = p.send(r, h, frame)
		if err == nil && res.StatusCode == 409 && res.Header.Get(result) == "miss" && frame[36] == 1 {
			res.Body.Close()
			// Drop stale references even if the full retry cannot be cached.
			p.mu.Lock()
			chunks(body, func(id digest, _ []byte) { delete(p.known, key(ns, id)) })
			p.mu.Unlock()
			frame = pack(body, nil)
			row.Mode = "retry"
			row.Framed += int64(len(frame))
			res, err = p.send(r, h, frame)
		}
		if err == nil && res.Header.Get(result) == "stored" {
			p.mu.Lock()
			if len(p.known) > 60000 {
				clear(p.known)
			}
			chunks(body, func(id digest, _ []byte) { p.known[key(ns, id)] = true })
			p.mu.Unlock()
		}
	}
	if err != nil {
		respond(502)
		return
	}
	defer res.Body.Close()
	for k, v := range clean(res.Header) {
		w.Header()[k] = v
	}
	if ack {
		w.Header().Set(result, "stored")
	}
	respond(res.StatusCode)
	ctl := http.NewResponseController(w)
	buf := make([]byte, 32768)
	for {
		ctl.SetWriteDeadline(time.Now().Add(time.Minute))
		if ctl.Flush() != nil {
			return
		}
		ctl.SetWriteDeadline(time.Time{})
		n, e := res.Body.Read(buf)
		ctl.SetWriteDeadline(time.Now().Add(time.Minute))
		if n > 0 {
			if _, err = w.Write(buf[:n]); err != nil {
				return
			}
		}
		if e == io.EOF {
			return
		}
		if e != nil {
			panic(http.ErrAbortHandler)
		}
	}
}

func main() {
	mode := flag.String("mode", "client", "client, server or tui")
	listen := flag.String("listen", "", "numeric loopback address and port")
	target := flag.String("target", "", "HTTP or HTTPS gateway base (server only, optional prefix) or root tunnel URL, e.g. http://localhost:8788. HTTP is plaintext")
	dir := flag.String("cache", "", "server private plaintext disk directory (required)")
	clientStats := flag.String("client-stats", "", "optional loopback client origin for tui")
	show := flag.Bool("tui", interactiveTerminal(), "show local client/server dashboard (automatic on foreground terminals, -tui=false for logs)")
	capacity := cacheSizeFlags(flag.CommandLine)
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("unexpected argument, use -tui or -tui=false")
	}
	if *mode != "tui" && *show && !interactiveTerminal() {
		log.Fatal("-tui requires a foreground terminal on stdin and stdout, use -tui=false for logs")
	}
	token := os.Getenv("CTXWIRE_TOKEN")
	if !validToken(token) {
		log.Fatal("CTXWIRE_TOKEN must be empty or at least 32 printable ASCII characters without whitespace")
	}
	var disk *cache
	port := "8787"
	switch *mode {
	case "tui":
		if *target == "" {
			*target = "http://127.0.0.1:8788"
		}
		if err := dashboard(*target, *clientStats, token); err != nil {
			log.Fatal(err)
		}
		return
	case "server":
		port = "8788"
		if *dir == "" {
			log.Fatal("specify -cache for server mode")
		}
		var err error
		disk, err = openCache(*dir, *capacity)
		if err != nil {
			log.Fatal("cannot open private cache")
		}
		go func() {
			for range time.Tick(time.Minute) {
				disk.Lock()
				disk.prune()
				disk.Unlock()
			}
		}()
	case "client":
		if *target == "" {
			*target = "http://127.0.0.1:8788"
		}
	default:
		log.Fatal("unknown mode")
	}
	if *listen == "" {
		*listen = "127.0.0.1:" + port
	}
	host, _, err := net.SplitHostPort(*listen)
	if err != nil || !net.ParseIP(host).IsLoopback() {
		log.Fatal("loopback listen address required")
	}
	p := newProxy(*target, token, disk)
	if p.target.Scheme == "http" {
		log.Print("WARNING: HTTP is plaintext. Protect prompts, API keys and tokens with HTTPS or an authenticated encrypted tunnel.")
	}
	s := http.Server{Addr: *listen, Handler: p, ReadTimeout: 5 * time.Minute, ReadHeaderTimeout: 10 * time.Second, IdleTimeout: time.Minute, MaxHeaderBytes: 65536, ErrorLog: log.New(io.Discard, "", 0)}
	if err := runProxy(&s, p, *mode, *show); err != nil {
		log.Fatal(err)
	}
}
