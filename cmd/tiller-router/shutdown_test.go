package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/tiller-router/tiller-router/internal/server"
)

// A request that never finishes on its own must not hold shutdown to the full
// budget: it is interrupted after the grace period with the shutdown cause.
func TestShutdownServersInterruptsLongRequests(t *testing.T) {
	baseCtx, interrupt := context.WithCancelCause(context.Background())
	defer interrupt(nil)
	causeCh := make(chan error, 1)
	started := make(chan struct{})
	srv := &http.Server{
		BaseContext: func(net.Listener) context.Context { return baseCtx },
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			close(started)
			<-r.Context().Done()
			causeCh <- context.Cause(r.Context())
		}),
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(ln) }()
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String())
		if err == nil {
			resp.Body.Close()
		}
	}()
	<-started

	begin := time.Now()
	if err := shutdownServers([]*http.Server{srv}, interrupt, 200*time.Millisecond, 2*time.Second); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if elapsed := time.Since(begin); elapsed > 1500*time.Millisecond {
		t.Fatalf("shutdown took %v, want it near the 200ms grace", elapsed)
	}
	select {
	case cause := <-causeCh:
		if !errors.Is(cause, server.ErrInterruptedShutdown) {
			t.Fatalf("cause = %v, want ErrInterruptedShutdown", cause)
		}
	case <-time.After(time.Second):
		t.Fatal("handler was never interrupted")
	}
}

func TestShutdownServersIdleReturnsImmediately(t *testing.T) {
	_, interrupt := context.WithCancelCause(context.Background())
	srv := &http.Server{Handler: http.NotFoundHandler()}
	begin := time.Now()
	if err := shutdownServers([]*http.Server{srv}, interrupt, time.Second, time.Second); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
	if time.Since(begin) > 500*time.Millisecond {
		t.Fatal("idle shutdown was slow")
	}
}
