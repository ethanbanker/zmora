package main

import (
	"io"
	"net"
	"net/http"
	"testing"
	"time"
)

// LAN connection resets on restart: shutdownServers lets an in-flight
// request finish instead of tearing its connection down (Close/exit did).
func TestShutdownServersLetsInFlightFinish(t *testing.T) {
	started := make(chan struct{})
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		time.Sleep(200 * time.Millisecond)
		io.WriteString(w, "done")
	})}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go srv.Serve(ln)
	type result struct {
		body string
		err  error
	}
	got := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + ln.Addr().String() + "/")
		if err != nil {
			got <- result{"", err}
			return
		}
		defer resp.Body.Close()
		b, err := io.ReadAll(resp.Body)
		got <- result{string(b), err}
	}()
	<-started
	shutdownServers([]*http.Server{srv}, 5*time.Second)
	r := <-got
	if r.err != nil || r.body != "done" {
		t.Fatalf("in-flight request across shutdown: %q %v", r.body, r.err)
	}
}
