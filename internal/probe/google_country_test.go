package probe

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"
)

const termsCountryAnchor = "<a class='opaque' href='/terms?hl=en#footnote-country-version' data-name='country-version'>Country version:</a>"

func termsHTML(body string) string {
	return "<!doctype html><html><head><title>Google Terms of Service – Privacy &amp; Terms – Google</title></head><body>" +
		body + "<h3 id='footnote-country-version' tabindex='-1'>country version</h3></body></html>"
}

func TestParseGoogleCountry(t *testing.T) {
	country := func(name string) string { return "<p>" + termsCountryAnchor + " " + name + "</p>" }
	type example struct {
		name string
		html string
		want string
	}
	for _, test := range []example{
		{"US with entity and unrelated country", termsHTML("<p>From Iran.</p>" + country("United&nbsp; States")), "US"},
		{"SG after substantial preamble", termsHTML("<script>" + strings.Repeat("x", 450<<10) + "</script>" + country("Singapore")), "SG"},
		{"CN", termsHTML(country("China")), "CN"},
		{"IR", termsHTML(country("Iran")), "IR"},
		{"AU", termsHTML(country("Australia")), "AU"},
		{"CA", termsHTML(country("Canada")), "CA"},
		{"DE", termsHTML(country("Germany")), "DE"},
		{"GB", termsHTML(country("United Kingdom")), "GB"},
		{"HK", termsHTML(country("Hong Kong")), "HK"},
		{"JP", termsHTML(country("Japan")), "JP"},
		{"KR", termsHTML(country("South Korea")), "KR"},
		{"TW", termsHTML(country("Taiwan")), "TW"},
		{"comments and script are ignored", termsHTML("<!--" + country("China") + "--><script>var sample = '" +
			country("United States") + "';</script>" + country("Singapore")), "SG"},
		{"markup inside quoted attributes is ignored", termsHTML("<div data-x=\"" + country("United States") + "\"></div>" +
			country("China")), "CN"},
		{"country is absent", termsHTML("<p>United States</p>"), ""},
		{"unknown country", termsHTML(country("Unknown location")), ""},
		{"unexpected nested content", termsHTML("<p>" + termsCountryAnchor + "<span>United States</span></p>"), ""},
		{"unexpected marker link", termsHTML("<p><a href='/terms?hl=en#another'>Country version:</a> United States</p>"), ""},
		{"duplicate same country", termsHTML(country("United States") + country("United States")), ""},
		{"conflicting country", termsHTML(country("United States") + country("China")), ""},
		{"duplicate outside matching paragraph", termsHTML(country("United States") + "<div>" + termsCountryAnchor + "</div>"), ""},
		{"duplicate attribute", termsHTML("<p><a href='/terms?hl=en#footnote-country-version' href='/other' data-name='country-version'>Country version:</a> United States</p>"), ""},
		{"challenge", "<title>Before you continue to Google</title>" + country("United States"), ""},
		{"truncated before page footnote", strings.Split(termsHTML(country("Singapore")), "<h3")[0], ""},
		{"truncated after country and footnote", strings.Split(termsHTML(country("Singapore")), "</body>")[0], ""},
		{"unclosed comment", termsHTML("<!--" + country("United States")), ""},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := parseGoogleCountry(test.html)
			if got != test.want || (err == nil) != (test.want != "") {
				t.Fatalf("country = %q, error = %v, want %q", got, err, test.want)
			}
		})
	}
}

func TestGoogleCountryResponse(t *testing.T) {
	document := termsHTML("<p>" + termsCountryAnchor + " Singapore</p>")
	gzipped := func(document string) []byte {
		t.Helper()
		var data bytes.Buffer
		w := gzip.NewWriter(&data)
		if _, err := io.WriteString(w, document); err != nil {
			t.Fatal(err)
		}
		if err := w.Close(); err != nil {
			t.Fatal(err)
		}
		return data.Bytes()
	}
	validGzip := gzipped(document)
	shortGzip := validGzip[:len(validGzip)-2]
	expandedGzip := gzipped(strings.Repeat("x", googleCountryMaxBody+1))
	unknownCountry := termsHTML("<p>" + termsCountryAnchor + " Unknown location</p>")
	for _, test := range []struct {
		name        string
		status      int
		encoding    string
		contentType string
		body        []byte
		want        string
		bytes       int64
		failure     string
	}{
		{"plain", 200, "", "text/html; charset=utf-8", []byte(document), "SG", int64(len(document)), ""},
		{"gzip", 200, "gzip", "text/html", validGzip, "SG", int64(len(validGzip)), ""},
		{"bad gzip trailer", 200, "gzip", "text/html", shortGzip, "", int64(len(shortGzip)), "format"},
		{"oversized transfer", 200, "", "text/html", []byte(strings.Repeat("x", googleCountryMaxWire+2)), "", GoogleCountryReadLimit, "format"},
		{"oversized decoded body", 200, "gzip", "text/html", expandedGzip, "", int64(len(expandedGzip)), "format"},
		{"partial status", 206, "", "text/html", []byte(document), "", 0, "http"},
		{"redirect", 302, "", "text/html", []byte(document), "", 0, "http"},
		{"throttled", 429, "", "text/html", []byte(document), "", 0, "rate_limited"},
		{"unexpected encoding", 200, "br", "text/html", []byte(document), "", 0, "format"},
		{"unexpected content type", 200, "", "application/json", []byte(document), "", 0, "format"},
		{"unknown country", 200, "", "text/html", []byte(unknownCountry), "", int64(len(unknownCountry)), "format"},
	} {
		t.Run(test.name, func(t *testing.T) {
			response := &http.Response{
				StatusCode:    test.status,
				Header:        http.Header{"Content-Type": {test.contentType}},
				ContentLength: -1,
				Body:          io.NopCloser(bytes.NewReader(test.body)),
			}
			if test.encoding != "" {
				response.Header.Set("Content-Encoding", test.encoding)
			}
			got, wireBytes, err := googleCountryResponse(response)
			failure := GoogleCountryFailure(err)
			if got != test.want || wireBytes != test.bytes || failure != test.failure {
				t.Fatalf("country = %q, wire bytes = %d, failure = %q (%v), want %q / %d / %q",
					got, wireBytes, failure, err, test.want, test.bytes, test.failure)
			}
		})
	}
}

func TestGoogleCountryResponseAccountsForPartialBody(t *testing.T) {
	for _, test := range []struct {
		name    string
		readErr error
		failure string
	}{
		{"truncated", io.ErrUnexpectedEOF, "network"},
		{"timed out", context.DeadlineExceeded, "timeout"},
	} {
		t.Run(test.name, func(t *testing.T) {
			const partial = "<!doctype html><html>"
			response := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/html"}},
				Body:       io.NopCloser(io.MultiReader(strings.NewReader(partial), iotest.ErrReader(test.readErr))),
			}
			got, wireBytes, err := googleCountryResponse(response)
			if got != "" || wireBytes != int64(len(partial)) || GoogleCountryFailure(err) != test.failure || !errors.Is(err, test.readErr) {
				t.Fatalf("country = %q, wire bytes = %d, error = %v", got, wireBytes, err)
			}
		})
	}
}

func TestGoogleCountryCheckedRejectsUnprovenTunnel(t *testing.T) {
	wantErr := errors.New("route mismatch")
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodConnect || req.Host != "policies.google.com:443" {
			t.Errorf("unexpected tunnel request %s %s", req.Method, req.Host)
		}
		conn, rw, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer conn.Close()
		_, _ = rw.WriteString("HTTP/1.1 200 Connection Established\r\n\r\n")
		_ = rw.Flush()
		_ = conn.SetReadDeadline(time.Now().Add(time.Second))
		if _, err := rw.ReadByte(); !errors.Is(err, io.EOF) {
			t.Errorf("tunnel received data after route error: %v", err)
		}
	}))
	defer server.Close()
	got, wireBytes, err := GoogleCountryChecked(context.Background(), server.URL, time.Second, func(context.Context, net.Conn) error {
		return wantErr
	})
	if got != "" || wireBytes != 0 || !errors.Is(err, wantErr) || !errors.Is(err, ErrRoute) || GoogleCountryFailure(err) != "route" {
		t.Fatalf("country = %q, wire bytes = %d, error = %v", got, wireBytes, err)
	}

	for _, proxy := range []string{"", "http://192.0.2.1:1000", "http://127.0.0.1", "http://user:secret@127.0.0.1:1000"} {
		got, wireBytes, err := GoogleCountryChecked(context.Background(), proxy, time.Second, func(context.Context, net.Conn) error {
			t.Error("invalid proxy reached route check")
			return nil
		})
		if got != "" || wireBytes != 0 || GoogleCountryFailure(err) != "route" {
			t.Fatalf("invalid proxy gave country = %q, wire bytes = %d, error = %v", got, wireBytes, err)
		}
	}
}
