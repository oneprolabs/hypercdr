package httpserver

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type updateRoundTripper func(*http.Request) (*http.Response, error)

func (f updateRoundTripper) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestUpdateReadRetriesTransientTimeoutAndHonorsDeadline(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("verified bytes")) }))
	defer server.Close()
	client := newUpdateClient()
	defer client.CloseIdleConnections()
	realTransport := client.Transport
	client.Transport = updateRoundTripper(func(r *http.Request) (*http.Response, error) {
		if calls.Add(1) <= 2 {
			return nil, &net.DNSError{Err: "temporary timeout", IsTimeout: true}
		}
		return realTransport.RoundTrip(r)
	})
	body, err := readUpdateFile(context.Background(), client, server.URL)
	if err != nil || string(body) != "verified bytes" || calls.Load() != 3 {
		t.Fatalf("retry recovery: calls=%d body=%q err=%v", calls.Load(), body, err)
	}
	calls.Store(0)
	client.Transport = updateRoundTripper(func(r *http.Request) (*http.Response, error) {
		calls.Add(1)
		return nil, &net.DNSError{Err: "timeout", IsTimeout: true}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err = readUpdateFile(ctx, client, server.URL); err == nil || calls.Load() != 1 {
		t.Fatalf("deadline did not stop retry: calls=%d err=%v", calls.Load(), err)
	}
}

func TestUpdateClientResolvesHostnameAndPreservesTLSVerification(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) }))
	defer server.Close()
	client := newUpdateClient()
	defer client.CloseIdleConnections()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(server.URL, "http://"))
	body, err := readUpdateFile(context.Background(), client, "http://localhost:"+port)
	if err != nil || string(body) != "ok" {
		t.Fatalf("hostname connection: %q %v", body, err)
	}
	secure := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("must not be read")) }))
	defer secure.Close()
	if _, err = client.Get(secure.URL); err == nil {
		t.Fatal("untrusted TLS certificate accepted")
	}
}

func TestStaticUpdateBadSignatureIsNotRetried(t *testing.T) {
	f := newStaticUpdateFixture(t)
	r := f.router()
	f.mu.Lock()
	f.files["/latest.json.sig"] = []byte("invalid signature")
	f.mu.Unlock()
	_, err := r.fetchStaticUpdate(context.Background(), f.server.URL, f.public, nil)
	if err == nil || f.calls.Load() != 2 {
		t.Fatalf("signature failure retried: calls=%d err=%v", f.calls.Load(), err)
	}
}
