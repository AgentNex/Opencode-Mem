package main

import (
	"context"
	"net"
	"net/http"
	"testing"
	"time"
)

// TestRunServerDrainsInFlightRequests verifies the shutdown ordering: runServer
// must not return, and therefore the caller's deferred store close must not run,
// while a request is still being handled.
func TestRunServerDrainsInFlightRequests(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-release
		w.WriteHeader(http.StatusOK)
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: handler}

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runServer(ctx, srv, ln, 5*time.Second) }()

	requestDone := make(chan struct{})
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err == nil {
			resp.Body.Close()
		}
		close(requestDone)
	}()

	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("handler never started")
	}
	cancel()

	// The handler is still blocked on release, so shutdown must still be
	// waiting: runServer returning here would close the store under it.
	select {
	case err := <-done:
		t.Fatalf("runServer returned before the handler drained: %v", err)
	case <-time.After(100 * time.Millisecond):
	}

	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runServer: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("runServer did not return after the handler completed")
	}
	<-requestDone
}
