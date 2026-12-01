package main

import (
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

var loopback = net.IPv4(127, 0, 0, 1).String()

func startListener(t *testing.T, queue chan<- event) net.Listener {
	t.Helper()
	l, err := listen(loopback + ":0")
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- serve(l, queue) }()
	t.Cleanup(func() { l.Close(); <-done })
	return l
}

func connectAndCheckClose(t *testing.T, l net.Listener) {
	t.Helper()
	c, err := net.DialTimeout("tcp", l.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := c.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("expected immediate close, got %v", err)
	}
}

func TestHandshakeAlertsWithoutData(t *testing.T) {
	arrived := make(chan event, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var hit event
		if r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&hit) != nil {
			t.Error("expected a JSON POST")
		}
		arrived <- hit
		w.WriteHeader(http.StatusNoContent)
	}))
	defer sink.Close()
	queue := make(chan event, 1)
	l := startListener(t, queue)
	connectAndCheckClose(t, l)
	select {
	case hit := <-queue:
		if err := post(sink.URL, hit); err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("no event for zero-byte connection")
	}
	select {
	case hit := <-arrived:
		if hit.Source != loopback || hit.Port != l.Addr().(*net.TCPAddr).Port || hit.Time.IsZero() {
			t.Fatalf("unexpected event: %+v", hit)
		}
	case <-time.After(time.Second):
		t.Fatal("relay did not receive alert")
	}
	for range 10 {
		connectAndCheckClose(t, l)
	}
	select {
	case <-queue:
		t.Fatal("repeat connection was not suppressed")
	case <-time.After(25 * time.Millisecond):
	}
}

func TestBindAndRelayGuardrails(t *testing.T) {
	for _, addr := range []string{":1234", net.IPv4zero.String() + ":0", "[::]:0", "localhost:0", net.IPv4(100, 64, 0, 1).String() + ":0"} {
		if l, err := listen(addr); err == nil {
			l.Close()
			t.Errorf("accepted %q", addr)
		}
	}
	for _, raw := range []string{"http://localhost:1234", "http://" + net.IPv4(192, 0, 2, 1).String() + ":1234", "http://user@" + loopback + ":1234", "http://" + loopback + ":1234/?unexpected=1", "http://" + loopback + ":70000"} {
		if err := validateRelay(raw); err == nil {
			t.Errorf("accepted %q", raw)
		}
	}
}

func TestFullQueueDoesNotBlockAcceptLoop(t *testing.T) {
	queue := make(chan event, 1)
	queue <- event{}
	l := startListener(t, queue)
	for range 3 {
		connectAndCheckClose(t, l)
	}
	if len(queue) != 1 {
		t.Fatal("queue changed size without a consumer")
	}
}

func TestSlowRelayDoesNotStallListener(t *testing.T) {
	started, release := make(chan struct{}), make(chan struct{})
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
	}))
	defer sink.Close()
	defer close(release)
	queue := make(chan event, 1)
	l := startListener(t, queue)
	connectAndCheckClose(t, l)
	sent := make(chan error, 1)
	go func() {
		select {
		case hit := <-queue:
			sent <- post(sink.URL, hit)
		case <-time.After(time.Second):
			sent <- io.EOF
		}
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("relay did not receive request")
	}
	connectAndCheckClose(t, l)
	select {
	case err := <-sent:
		if err == nil {
			t.Fatal("stalled relay must time out")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("relay deadline did not bound delivery")
	}
}

func TestSocketActivationRejectsInvalidMetadata(t *testing.T) {
	t.Setenv("LISTEN_PID", "0")
	t.Setenv("LISTEN_FDS", "1")
	if l, err := activatedListener(); err == nil {
		l.Close()
		t.Fatal("accepted an activation socket meant for another process")
	}
}

func TestRelayFailureAndRedirect(t *testing.T) {
	redirected := make(chan struct{}, 1)
	sink := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/failed":
			w.WriteHeader(http.StatusServiceUnavailable)
		case "/redirect":
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
		default:
			redirected <- struct{}{}
		}
	}))
	defer sink.Close()
	for _, path := range []string{"/failed", "/redirect"} {
		if err := post(sink.URL+path, event{}); err == nil {
			t.Errorf("relay %s did not report error", path)
		}
	}
	select {
	case <-redirected:
		t.Fatal("followed redirect")
	default:
	}
}
