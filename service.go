package main

import (
	"context"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
	"golang.org/x/term"
)

func interactiveTerminal() bool {
	fd := int(os.Stdin.Fd())
	if !term.IsTerminal(fd) || !term.IsTerminal(int(os.Stdout.Fd())) {
		return false
	}
	// A background shell job may inherit both terminals but must not read input.
	fg, err := unix.IoctlGetInt(fd, unix.TIOCGPGRP)
	return err != nil || fg == 0 || fg == unix.Getpgrp()
}

func runProxy(s *http.Server, p *proxy, role string, show bool) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer stop()
	ln, err := net.Listen("tcp", s.Addr)
	if err != nil {
		return err
	}
	addr := ln.Addr().String()
	done := make(chan error, 1)
	go func() {
		done <- s.Serve(ln)
		stop()
	}()
	var uiErr error
	if show {
		uiErr = display(ctx, []panel{{role: role}}, p.token, p, addr)
	} else {
		log.Printf("ctxwire %s listening on %s (%s)", role, addr, authStatus(p.token))
		<-ctx.Done()
	}
	// Restore the terminal before waiting for open streams.
	drain, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err = s.Shutdown(drain); err != nil {
		s.Close()
		log.Print("shutdown deadline reached, closed active connections")
	}
	if err = <-done; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return uiErr
}
