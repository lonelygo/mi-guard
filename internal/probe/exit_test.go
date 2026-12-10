package probe

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestExitCheckedVerifiesRouteAndParsesCanonicalPublicIP(t *testing.T) {
	t.Parallel()
	var hits atomic.Int32
	origin := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		hits.Add(1)
		_, _ = response.Write([]byte("ip=2606:4700:4700:0000:0000:0000:0000:1111\nloc=us\ncolo=lax\nwarp=ON\n"))
	}))
	defer origin.Close()
	proxy := startConnectProxy(t)
	defer proxy.Close()

	checked := false
	result, err := ExitChecked(context.Background(), proxy.URL(), origin.URL, time.Second, func(context.Context, net.Conn) error {
		if hits.Load() != 0 {
			return errors.New("trace request arrived before route proof")
		}
		checked = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if !checked || hits.Load() != 1 || result != (ExitResult{IP: "2606:4700:4700::1111", Country: "US", Colo: "LAX", Warp: "on"}) {
		t.Fatalf("checked=%t hits=%d result=%+v", checked, hits.Load(), result)
	}
}

func TestExitCheckedRejectsMissingTraceAndNonPublicIPs(t *testing.T) {
	t.Parallel()
	if _, err := ExitChecked(context.Background(), "", "", time.Second, nil); err == nil || !strings.Contains(err.Error(), "not configured") {
		t.Fatalf("missing trace error = %v", err)
	}
	for _, ip := range []string{"", "not-an-ip", "127.0.0.1", "10.0.0.1", "100.64.0.1", "203.0.113.1", "fe80::1", "2001:db8::1"} {
		ip := ip
		t.Run(ip, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
				_, _ = response.Write([]byte("ip=" + ip + "\nloc=QQ\nwarp=maybe\n"))
			}))
			defer server.Close()
			_, err := ExitChecked(context.Background(), "", server.URL, time.Second, func(context.Context, net.Conn) error { return nil })
			if err == nil || !errors.Is(err, ErrNoPublicExit) {
				t.Fatalf("IP %q error = %v", ip, err)
			}
		})
	}
}
