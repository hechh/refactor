package transport

import (
	"context"
	"errors"
	"io"
	"net/http"
	"testing"
	"time"
)

func TestServer(t *testing.T) {
	t.Run("[BR-12/AC-13] bound address is usable immediately", func(t *testing.T) {
		srv := NewServer(Config{Addr: "127.0.0.1:0", ReadHeaderTimeout: time.Second}, http.HandlerFunc(
			func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ready") }), nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := srv.Stop(ctx); err != nil {
				t.Error(err)
			}
		}()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+srv.Addr(), nil)
		if err != nil {
			t.Fatal(err)
		}
		rsp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer rsp.Body.Close()
		body, err := io.ReadAll(rsp.Body)
		if err != nil || rsp.StatusCode != http.StatusOK || string(body) != "ready" {
			t.Fatalf("listener did not serve configured handler: %s (%v)", body, err)
		}
	})
	t.Run("[BR-12/AC-13] rejects invalid bind before readiness", func(t *testing.T) {
		srv := NewServer(Config{Addr: "invalid"}, http.NotFoundHandler(), nil)
		if err := srv.Start(context.Background()); err == nil || srv.Addr() != "" {
			t.Fatalf("invalid listener was reported ready: %v", err)
		}
	})
	t.Run("[BR-12/AC-13] forced close cancels in-flight request after timeout", func(t *testing.T) {
		entered, exited := make(chan struct{}), make(chan struct{})
		srv := NewServer(Config{Addr: "127.0.0.1:0"}, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			close(entered)
			<-r.Context().Done()
			close(exited)
		}), nil)
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if err := srv.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer srv.Stop(ctx)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+srv.Addr(), nil)
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan error, 1)
		go func() {
			rsp, err := http.DefaultClient.Do(req)
			if rsp != nil {
				err = errors.Join(err, rsp.Body.Close())
			}
			result <- err
		}()
		select {
		case <-entered:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		deadline, stop := context.WithTimeout(ctx, time.Millisecond)
		defer stop()
		if err := srv.Stop(deadline); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("stop = %v", err)
		}
		select {
		case <-exited:
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case <-srv.Done():
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
		select {
		case err := <-result:
			if err == nil {
				t.Fatal("interrupted request succeeded")
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	})
}
