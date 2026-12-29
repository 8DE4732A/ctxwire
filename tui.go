package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"golang.org/x/term"
)

type panel struct {
	role, origin, state string
	data                snapshot
	last                time.Time
	pending             bool
}
type update struct {
	index   int
	data    snapshot
	problem string
}

func localOrigin(s string) bool {
	u, e := url.Parse(s)
	return e == nil && u.Scheme == "http" && net.ParseIP(u.Hostname()).IsLoopback() && u.User == nil && u.Path == "" && u.RawQuery == "" && u.Fragment == "" && !u.ForceQuery
}

func poll(ctx context.Context, origin, role, token string) (snapshot, string) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, e := http.NewRequestWithContext(ctx, "GET", origin+statsPath, nil)
	if e != nil {
		return snapshot{}, "invalid origin"
	}
	if token != "" {
		req.Header.Set(auth, token)
	}
	// RoundTrip cannot follow redirects to a different host with the token.
	res, e := transport.RoundTrip(req)
	if e != nil {
		return snapshot{}, "offline"
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		return snapshot{}, fmt.Sprintf("HTTP %d", res.StatusCode)
	}
	b, e := io.ReadAll(io.LimitReader(res.Body, 32769))
	var s snapshot
	if e != nil || len(b) > 32768 || json.Unmarshal(b, &s) != nil || s.Role != role || len(s.Recent) > historyLimit || (role == "server" && (s.Cache == nil || s.Cache.Quota <= 0)) {
		return snapshot{}, "invalid stats"
	}
	for _, r := range s.Recent {
		if r.Path != "custom" && endpoint(r.Path) == "" {
			return snapshot{}, "invalid path"
		}
		switch r.Mode {
		case "delta", "full", "retry", "-":
		default:
			return snapshot{}, "invalid mode"
		}
	}
	return s, ""
}

func (p *panel) apply(u update, now time.Time) {
	p.pending = false
	p.state = u.problem
	if u.problem == "" {
		p.data = u.data
		p.last = now
	}
}

func human(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	v := float64(n)
	for _, unit := range []string{"KiB", "MiB", "GiB", "TiB", "PiB", "EiB"} {
		v /= 1024
		if v < 1024 {
			return fmt.Sprintf("%.1f %s", v, unit)
		}
	}
	return "-"
}
func percent(value float64) string {
	if value > 0 && value < 0.05 {
		return "<0.1%"
	}
	if value > 99.95 && value < 100 {
		return ">99.9%"
	}
	return fmt.Sprintf("%.1f%%", value)
}
func savings(raw, frame int64) string {
	if raw <= 0 {
		return "-"
	}
	return percent(100 * (1 - float64(frame)/float64(raw)))
}
func (p panel) view(now time.Time, rows int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s  ", strings.ToUpper(p.role))
	if p.last.IsZero() {
		return b.String() + p.state + "\n"
	}
	age := now.Sub(p.last).Truncate(time.Second)
	if p.state != "" || age >= 3*time.Second {
		fmt.Fprintf(&b, "STALE %s  ", p.state)
	} else {
		b.WriteString("LIVE  ")
	}
	s := p.data
	fmt.Fprintf(&b, "%s ago | up %s | active %d | completed %d\n", age, time.Duration(s.Uptime)*time.Second, s.Active, s.Completed)
	if c := s.Cache; c != nil {
		fmt.Fprintf(&b, "Disk %s / %s (%s)  %d blocks\nHits %d  misses %d  evicted %d\n", human(c.Used), human(c.Quota), percent(100*float64(c.Used)/float64(c.Quota)), c.Blocks, c.Hits, c.Misses, c.Evictions)
	}
	verb := "received"
	if p.role == "client" {
		verb = "prepared"
		if s.LastAttempt.IsZero() {
			b.WriteString("Tunnel: no completed connection attempt yet\n")
		} else {
			status := "transport error"
			if s.LastHTTP != 0 {
				status = fmt.Sprintf("HTTP %d", s.LastHTTP)
			}
			fmt.Fprintf(&b, "Tunnel: last attempt %s at %s\n", status, s.LastAttempt.Local().Format("15:04:05"))
		}
	}
	fmt.Fprintf(&b, "Raw %s  framed (%s) %s  saved %s\n", human(s.Raw), verb, human(s.Framed), savings(s.Raw, s.Framed))
	b.WriteString("Start    Path                 HTTP  hdr ms  end ms     raw B   frame B mode\n")
	for i, r := range s.Recent {
		if i >= rows {
			break
		}
		fmt.Fprintf(&b, "%s %-20s %4d %7d %7d %9d %9d %s\n", r.At.Local().Format("15:04:05"), r.Path, r.Status, r.HeaderMS, r.DurationMS, r.Raw, r.Framed, r.Mode)
	}
	return b.String()
}

func dashboard(server, client, token string) error {
	panels := []panel{{role: "server", origin: server, state: "connecting"}}
	if client != "" {
		panels = append(panels, panel{role: "client", origin: client, state: "connecting"})
	}
	for _, p := range panels {
		if !localOrigin(p.origin) {
			return errors.New("tui requires numeric loopback HTTP origins, e.g. http://127.0.0.1:8788")
		}
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	return display(ctx, panels, token, nil, "")
}

func display(ctx context.Context, panels []panel, token string, local *proxy, addr string) error {
	fd := int(os.Stdin.Fd())
	interactive := interactiveTerminal()
	keys := make(chan byte, 1)
	if interactive {
		old, e := term.MakeRaw(fd)
		if e != nil {
			return errors.New("cannot initialize terminal")
		}
		defer term.Restore(fd, old)
		fmt.Print("\033[?1049h\033[?25l")
		defer fmt.Print("\033[?25h\033[?1049l")
		go func() {
			var k [1]byte
			for {
				if _, err := io.ReadFull(os.Stdin, k[:]); err != nil {
					keys <- 'q'
					return
				}
				keys <- k[0]
				if k[0] == 'q' || k[0] == 'Q' || k[0] == 3 {
					return
				}
			}
		}()
	}
	updates := make(chan update, len(panels))
	refresh := func() {
		if local != nil {
			s, ok := local.snapshot()
			u := update{data: s}
			if !ok {
				u.problem = "cache busy"
			}
			panels[0].apply(u, time.Now())
			return
		}
		for i, p := range panels {
			if p.pending {
				continue
			}
			panels[i].pending = true
			go func() { s, e := poll(ctx, p.origin, p.role, token); updates <- update{i, s, e} }()
		}
	}
	draw := func() {
		width, height := 100, 80
		if interactive {
			if w, h, e := term.GetSize(fd); e == nil && w > 0 && h > 0 {
				width, height = w, h
			}
		}
		rows := (height-4)/len(panels) - 6
		var b strings.Builder
		if local != nil {
			fmt.Fprintf(&b, "CTXWIRE   q / Ctrl+C stops %s   |   r refresh\nListening on %s | %s | request payloads only\n\n", panels[0].role, addr, authStatus(token))
		} else {
			fmt.Fprintf(&b, "CTXWIRE   %s | request payloads only | r refresh   q detach\n\n", authStatus(token))
		}
		for _, p := range panels {
			b.WriteString(p.view(time.Now(), rows))
			b.WriteString("\n")
		}
		if !interactive {
			fmt.Print(b.String())
			return
		}
		lines := strings.Split(b.String(), "\n")
		var screen strings.Builder
		screen.WriteString("\033[H")
		for i, line := range lines {
			if i >= height {
				break
			}
			if i > 0 {
				screen.WriteString("\r\n")
			}
			screen.WriteString(line[:min(len(line), width)])
			screen.WriteString("\033[K")
		}
		screen.WriteString("\033[J")
		fmt.Print(screen.String())
	}
	refresh()
	if interactive || local != nil {
		draw()
	}
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	received := 0
	for {
		select {
		case <-ctx.Done():
			return nil
		case k := <-keys:
			switch k {
			case 'q', 'Q', 3:
				return nil
			case 'r', 'R':
				refresh()
				draw()
			}
		case <-tick.C:
			if interactive {
				refresh()
				draw()
			}
		case u := <-updates:
			panels[u.index].apply(u, time.Now())
			received++
			if interactive {
				draw()
			} else if received == len(panels) {
				draw()
				for _, p := range panels {
					if p.state != "" {
						return errors.New("stats unavailable")
					}
				}
				return nil
			}
		}
	}
}
