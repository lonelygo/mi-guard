package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"io"
	"net"
	"os"
	"testing"
	"time"
)

// Reproduce the timing signature locally with genuine HTTP/2 control frames.
// The longer replay is opt-in so normal unit tests don't wait 75 seconds.
func TestLocalIdleReplay(t *testing.T) {
	if os.Getenv("MI_GUARD_IDLE_REPLAY") != "1" {
		t.Skip("set MI_GUARD_IDLE_REPLAY=1 for the wall-clock replay")
	}
	for _, tc := range []struct {
		name         string
		wall, period time.Duration
		outcome      string
	}{
		{"50s", 50 * time.Second, 0, "closed"},
		{"61s", 61340 * time.Millisecond, 0, "closed"},
		{"75s", 90 * time.Second, 0, "ok"},
		{"periodic", 50 * time.Second, 20 * time.Second, "ok"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			cert, opt := idleServer(t)
			opt.Idle = 75 * time.Second
			opt.PingInterval = tc.period
			l, e := net.Listen("tcp", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer l.Close()
			relay := startConnectProxy(t)
			defer relay.Close()
			peerErr := make(chan error, 1)
			go func() {
				peerErr <- func() error {
					c, err := l.Accept()
					if err != nil {
						return err
					}
					defer c.Close()
					server := tls.Server(c, &tls.Config{Certificates: cert.TLS.Certificates, NextProtos: []string{"h2"}})
					defer server.Close()
					_ = c.SetDeadline(time.Now().Add(5 * time.Second))
					reader := bufio.NewReaderSize(server, maxIdleFrame+9)
					if _, err := io.ReadFull(reader, make([]byte, len(idlePreface))); err != nil {
						return err
					}
					if err := idleWriteFrame(server, 4, 0, nil); err != nil {
						return err
					}
					count := 0
					for {
						kind, flags, body, err := idleReadFrame(reader)
						if err != nil {
							if idleTimeout(err) && tc.outcome == "closed" && count == 1 {
								return nil
							}
							return err
						}
						if kind != 6 || flags&1 != 0 {
							continue
						}
						count++
						if err := idleWriteFrame(server, 6, 1, body); err != nil {
							return err
						}
						if tc.outcome == "ok" && (tc.period == 0 && count == 2 || tc.period > 0 && count == 5) {
							return nil
						}
						if err := c.SetDeadline(time.Now().Add(tc.wall)); err != nil {
							return err
						}
					}
				}()
			}()
			stream, err := OpenIdle(context.Background(), relay.URL(), "https://"+l.Addr().String(), opt, func(context.Context, net.Conn) error { return nil })
			if err != nil {
				t.Fatal(err)
			}
			result := stream.Run(context.Background())
			t.Logf("idle %v, outcome %s, metered %d B", result.IdleElapsed, result.Outcome, result.Bytes)
			if err := <-peerErr; err != nil {
				t.Fatal(err)
			}
			expected := opt.Idle
			if tc.outcome == "closed" {
				expected = tc.wall
			}
			if result.Outcome != tc.outcome || result.IdleElapsed < expected-100*time.Millisecond || result.IdleElapsed > expected+2*time.Second {
				t.Fatalf("unexpected result: %+v", result)
			}
		})
	}
}
