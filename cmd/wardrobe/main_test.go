package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/susaluj/wardrobe/internal/config"
)

func freePort(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	return addr
}

func envWith(m map[string]string) config.Getenv {
	return func(k string) string { return m[k] }
}

func TestRun_badConfig(t *testing.T) {
	var stderr bytes.Buffer
	code := run(nil, envWith(map[string]string{config.Prefix + "ADDR": "nope"}), io.Discard, &stderr)
	if code != 2 {
		t.Errorf("exit %d, want 2", code)
	}
	if !strings.Contains(stderr.String(), "configuration error") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestServe_startsAndShutsDown(t *testing.T) {
	addr := freePort(t)
	cfg, err := config.Load(envWith(map[string]string{
		config.Prefix + "ADDR":      addr,
		config.Prefix + "DATA_DIR":  t.TempDir(),
		config.Prefix + "SMTP_HOST": "127.0.0.1",
		config.Prefix + "SMTP_FROM": "wardrobe@example.com",
	}))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log) }()

	waitHealthy(t, addr)
	if res, err := http.Get("http://" + addr + "/manifest.json"); err != nil || res.StatusCode != http.StatusOK {
		t.Errorf("manifest: %v %v", err, res)
	}

	var out bytes.Buffer
	if code := run([]string{"healthcheck"}, envWith(map[string]string{config.Prefix + "ADDR": addr}), &out, io.Discard); code != 0 {
		t.Errorf("healthcheck exit %d", code)
	}
	if !strings.Contains(out.String(), `"status":"ok"`) {
		t.Errorf("healthcheck output %q", out.String())
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("serve returned %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("serve did not stop")
	}
}

func TestRun_servesUntilSignal(t *testing.T) {
	addr := freePort(t)
	env := envWith(map[string]string{
		config.Prefix + "ADDR":     addr,
		config.Prefix + "DATA_DIR": t.TempDir(),
	})
	done := make(chan int, 1)
	go func() { done <- run(nil, env, io.Discard, io.Discard) }()
	waitHealthy(t, addr)
	if err := syscall.Kill(syscall.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	select {
	case code := <-done:
		if code != 0 {
			t.Errorf("exit %d, want 0", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not exit after SIGTERM")
	}
}

func TestRun_serveErrorExits1(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	code := run(nil, envWith(map[string]string{
		config.Prefix + "ADDR":     ln.Addr().String(),
		config.Prefix + "DATA_DIR": t.TempDir(),
	}), io.Discard, io.Discard)
	if code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
}

func TestBootstrapAdmin(t *testing.T) {
	addr := freePort(t)
	dir := t.TempDir()
	env := envWith(map[string]string{
		config.Prefix + "ADDR":           addr,
		config.Prefix + "DATA_DIR":       dir,
		config.Prefix + "ADMIN_EMAIL":    "root@example.com",
		config.Prefix + "ADMIN_PASSWORD": "a long bootstrap password",
	})
	cfg, err := config.Load(env)
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serve(ctx, cfg, log) }()
	waitHealthy(t, addr)

	resp, err := http.Get("http://" + addr + "/login")
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Errorf("login page status %d: setup wizard should be skipped", resp.StatusCode)
	}
	cancel()
	<-done

	ctx2, cancel2 := context.WithCancel(context.Background())
	go func() { done <- serve(ctx2, cfg, log) }()
	waitHealthy(t, addr)
	cancel2()
	if err := <-done; err != nil {
		t.Errorf("second start with existing admin: %v", err)
	}

	weak, _ := config.Load(envWith(map[string]string{
		config.Prefix + "ADDR":           freePort(t),
		config.Prefix + "DATA_DIR":       t.TempDir(),
		config.Prefix + "ADMIN_EMAIL":    "root@example.com",
		config.Prefix + "ADMIN_PASSWORD": "short",
	}))
	if err := serve(context.Background(), weak, log); err == nil || !strings.Contains(err.Error(), "bootstrap admin") {
		t.Errorf("weak bootstrap password: %v", err)
	}
}

func TestServe_listenFailure(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	cfg, _ := config.Load(envWith(map[string]string{
		config.Prefix + "ADDR":     ln.Addr().String(),
		config.Prefix + "DATA_DIR": t.TempDir(),
	}))
	if err := serve(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("expected listen error on occupied port")
	}
}

func TestServe_dbFailure(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "f")
	if err := writeFile(file); err != nil {
		t.Fatal(err)
	}
	cfg, _ := config.Load(envWith(map[string]string{
		config.Prefix + "ADDR":     freePort(t),
		config.Prefix + "DATA_DIR": filepath.Join(file, "x"),
	}))
	if err := serve(context.Background(), cfg, slog.New(slog.NewTextHandler(io.Discard, nil))); err == nil {
		t.Error("expected db error")
	}
}

func TestHealthcheck_down(t *testing.T) {
	var stderr bytes.Buffer
	cfg, _ := config.Load(envWith(map[string]string{config.Prefix + "ADDR": "0.0.0.0:1"}))
	if code := healthcheck(cfg, io.Discard, &stderr); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "unhealthy") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func TestHealthcheck_non200(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	})}
	go func() { _ = srv.Serve(ln) }()
	defer srv.Close()
	cfg, _ := config.Load(envWith(map[string]string{config.Prefix + "ADDR": ln.Addr().String()}))
	var stderr bytes.Buffer
	if code := healthcheck(cfg, io.Discard, &stderr); code != 1 {
		t.Errorf("exit %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "status 503") {
		t.Errorf("stderr %q", stderr.String())
	}
}

func waitHealthy(t *testing.T, addr string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		resp, err := http.Get("http://" + addr + "/healthz")
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("server never became healthy")
}
