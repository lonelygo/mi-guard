package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func idleServer(t *testing.T) (*httptest.Server, IdleOptions) {
	t.Helper()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("idle probe sent application request") }))
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	return server, IdleOptions{Idle: 75 * time.Millisecond, Timeout: 2 * time.Second, MaxBytes: 128 << 10, RootCAs: roots}
}

func TestIdleSeparatesServerControlAndTransportErrors(t *testing.T) {
	if err := idleControlFrame(io.Discard, 7, 0, make([]byte, 8), true); !errors.Is(err, errIdleGoAway) {
		t.Fatal(err)
	}
	if err := idleControlFrame(io.Discard, 6, 0, make([]byte, 8), true); !errors.Is(err, errIdleUnsupported) {
		t.Fatal(err)
	}
	if err := idleControlFrame(io.Discard, 4, 0, nil, true); !errors.Is(err, errIdleUnsupported) {
		t.Fatal(err)
	}
}

func TestVerifiedIdleAndPing(t *testing.T) {
	server, opt := idleServer(t)
	relay := startConnectProxy(t)
	defer relay.Close()
	for _, test := range []struct {
		name    string
		period  time.Duration
		budget  int64
		noRoots bool
		want    string
	}{
		{"silent", 0, 0, false, "ok"}, {"active", 20 * time.Millisecond, 0, false, "ok"},
		{"wire limit", 0, 150, false, "budget"}, {"certificate", 0, 0, true, "dial"},
	} {
		t.Run(test.name, func(t *testing.T) {
			o := opt
			o.PingInterval = test.period
			if test.budget != 0 {
				o.MaxBytes = test.budget
			}
			if test.noRoots {
				o.RootCAs = x509.NewCertPool()
			}
			checked := false
			stream, err := OpenIdle(context.Background(), relay.URL(), server.URL, o, func(context.Context, net.Conn) error { checked = true; return nil })
			if err != nil || !checked {
				t.Fatalf("open %v, verified %t", err, checked)
			}
			got := stream.Run(context.Background())
			if got.Outcome != test.want || (test.want == "budget" && got.Bytes != 0) || (test.want != "budget" && got.Bytes <= 0) || got.Bytes > o.MaxBytes || got.Outcome == "ok" && got.IdleElapsed < o.Idle {
				t.Fatalf("idle: %+v", got)
			}
		})
	}
	_, err := OpenIdle(context.Background(), relay.URL(), server.URL, opt, func(context.Context, net.Conn) error { return errors.New("wrong route") })
	if !errors.Is(err, ErrRoute) {
		t.Fatal(err)
	}
	stream, err := OpenIdle(context.Background(), relay.URL(), server.URL, opt, func(context.Context, net.Conn) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if got := stream.Run(ctx); got.Outcome != "canceled" {
		t.Fatal(got)
	}
}

// Deterministic server-side early close at a scaled idle deadline.
func TestIdleDetectsPeerShutdown(t *testing.T) {
	cert, opt := idleServer(t)
	relay := startConnectProxy(t)
	defer relay.Close()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	done := make(chan error, 1)
	go func() {
		done <- func() error {
			c, err := listener.Accept()
			if err != nil {
				return err
			}
			defer c.Close()
			_ = c.SetDeadline(time.Now().Add(2 * time.Second))
			peer := tls.Server(c, &tls.Config{Certificates: cert.TLS.Certificates, NextProtos: []string{"h2"}})
			reader := bufio.NewReaderSize(peer, 16393)
			if _, err = io.ReadFull(reader, make([]byte, len(idlePreface))); err != nil {
				return err
			}
			if err = idleWriteFrame(peer, 4, 0, nil); err != nil {
				return err
			}
			for {
				k, f, p, err := idleReadFrame(reader)
				if err != nil {
					return err
				}
				if k != 6 || f&1 != 0 {
					continue
				}
				if err = idleWriteFrame(peer, 6, 1, p); err != nil {
					return err
				}
				return peer.Close()
			}
		}()
	}()
	stream, err := OpenIdle(context.Background(), relay.URL(), "https://"+listener.Addr().String(), opt, func(context.Context, net.Conn) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	result := stream.Run(context.Background())
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if result.Outcome != "closed" || result.IdleElapsed <= 0 || result.IdleElapsed >= opt.Idle {
		t.Fatalf("%+v", result)
	}
}
