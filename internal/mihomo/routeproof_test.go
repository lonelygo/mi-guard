package mihomo

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestVerifiedTunnelBindsEntryToOneProvenTCPTracker(t *testing.T) {
	conn, closePair := tcpPair(t)
	defer closePair()
	source := conn.LocalAddr().(*net.TCPAddr).Port
	inbound := conn.RemoteAddr().(*net.TCPAddr).Port
	tracker := func(port int, network, peer string) string {
		return fmt.Sprintf("{\"metadata\":{\"network\":%q,\"remoteDestination\":%q,\"sourcePort\":%d,\"inboundPort\":%d},\"chains\":[\"leaf\",\"bench\"]}", network, peer, source, port)
	}
	right := tracker(inbound, "tcp", "1.1.1.1:8443")
	for _, tc := range []struct {
		name, rows, want string
	}{
		{"matched", tracker(inbound%65535+1, "tcp", "8.8.8.8") + "," + right, "1.1.1.1"},
		{"no listener", tracker(0, "tcp", "8.8.8.8"), ""},
		{"unknown", tracker(inbound, "tcp", "unresolved.example"), ""},
		{"unexpected peer format", strings.Replace(right, `"1.1.1.1:8443"`, `{"address":"1.1.1.1"}`, 1), ""},
		{"unexpected network format", strings.Replace(right, `"tcp"`, `42`, 1), ""},
		{"private", tracker(inbound, "tcp", "10.0.0.3"), ""},
		{"udp", tracker(inbound, "udp", "1.0.0.1"), ""},
		{"ambiguous", right + "," + tracker(inbound, "tcp", "8.8.8.8"), ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				fmt.Fprintf(w, "{\"connections\":[%s]}", tc.rows)
			}))
			defer server.Close()
			proof, err := New(server.URL, "").VerifiedTunnel(context.Background(), conn, false, "bench", "leaf")
			if err != nil || proof.EntryIP != tc.want || len(proof.Chains) != 2 {
				t.Fatalf("got %#v %v", proof, err)
			}
		})
	}
}

func TestVerifyRoutePollsForMatchingLiveTracker(t *testing.T) {
	t.Parallel()
	connection, closePair := tcpPair(t)
	defer closePair()
	local := connection.LocalAddr().(*net.TCPAddr).Port
	inbound := connection.RemoteAddr().(*net.TCPAddr).Port
	var requests atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		if requests.Add(1) < 3 {
			_, _ = response.Write([]byte(`{"connections":[]}`))
			return
		}
		fmt.Fprintf(response, `{"connections":[{"metadata":{"sourcePort":"%d","inboundPort":"%d"},"chains":["candidate","bench"]}]}`, local, inbound)
	}))
	defer controller.Close()

	if err := New(controller.URL, "").VerifyRoute(context.Background(), connection, "bench", "candidate"); err != nil {
		t.Fatal(err)
	}
	if requests.Load() < 3 {
		t.Fatalf("proof did not poll, requests=%d", requests.Load())
	}
}

func TestVerifyRouteRejectsMatchingTunnelOnWrongChain(t *testing.T) {
	t.Parallel()
	connection, closePair := tcpPair(t)
	defer closePair()
	local := connection.LocalAddr().(*net.TCPAddr).Port
	inbound := connection.RemoteAddr().(*net.TCPAddr).Port
	controller := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		fmt.Fprintf(response, `{"connections":[{"metadata":{"sourcePort":%d,"inboundPort":%d},"chains":["candidate","stale-group"]}]}`, local, inbound)
	}))
	defer controller.Close()

	err := New(controller.URL, "").VerifyRoute(context.Background(), connection, "bench", "candidate")
	if err == nil {
		t.Fatal("wrong live chain was accepted")
	}
}

func TestVerifyRouteHonorsContextWhenTrackerMissing(t *testing.T) {
	t.Parallel()
	connection, closePair := tcpPair(t)
	defer closePair()
	controller := httptest.NewServer(http.HandlerFunc(func(response http.ResponseWriter, request *http.Request) {
		_, _ = response.Write([]byte(`{"connections":[]}`))
	}))
	defer controller.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 55*time.Millisecond)
	defer cancel()
	if err := New(controller.URL, "").VerifyRoute(ctx, connection, "bench"); err == nil {
		t.Fatal("missing tracker was accepted")
	}
}

func TestExactExitRouteUsesBothPortsAndOneCompleteTracker(t *testing.T) {
	t.Parallel()
	conn, closePair := tcpPair(t)
	defer closePair()
	source := conn.LocalAddr().(*net.TCPAddr).Port
	inbound := conn.RemoteAddr().(*net.TCPAddr).Port
	tracker := func(port int, chains string) string {
		return fmt.Sprintf(`{"metadata":{"sourcePort":%d,"inboundPort":%d},"chains":%s}`, source, port, chains)
	}
	right := tracker(inbound, `["node","bench"]`)
	for _, tc := range []struct {
		name, trackers string
		ok             bool
	}{
		{"right listener", right, true},
		{"another listener", tracker(inbound%65535+1, `["other"]`) + "," + right, true},
		{"missing inbound", tracker(0, `["node","bench"]`), false},
		{"uncertain second tracker", right + "," + tracker(0, `["node","bench"]`), false},
		{"duplicate tracker", right + "," + right, false},
		{"extra hop", tracker(inbound, `["node","bench","other"]`), false},
		{"wrong group", tracker(inbound, `["node","other"]`), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				fmt.Fprintf(w, `{"connections":[%s]}`, tc.trackers)
			}))
			defer server.Close()
			err := New(server.URL, "").VerifyExactRoute(context.Background(), conn, "bench", "node")
			if (err == nil) != tc.ok {
				t.Fatalf("VerifyExactRoute() error = %v, want success = %v", err, tc.ok)
			}
		})
	}
}

func tcpPair(t *testing.T) (net.Conn, func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		connection, _ := listener.Accept()
		accepted <- connection
	}()
	client, err := net.Dial("tcp", listener.Addr().String())
	if err != nil {
		listener.Close()
		t.Fatal(err)
	}
	server := <-accepted
	return client, func() {
		_ = client.Close()
		_ = server.Close()
		_ = listener.Close()
	}
}
