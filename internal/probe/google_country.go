package probe

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	googleTermsURL       = "https://policies.google.com/terms?hl=en"
	googleCountryMaxWire = 1 << 20
	googleCountryMaxBody = 2 << 20

	// GoogleCountryReadLimit includes the one-byte overflow check.
	GoogleCountryReadLimit int64 = googleCountryMaxWire + 1
)

var (
	errGoogleCountryFormat = errors.New("unexpected Google Terms response format")
	errGoogleCountryField  = fmt.Errorf("%w: no unique recognized country version", errGoogleCountryFormat)
)

type googleCountryHTTPError int

func (e googleCountryHTTPError) Error() string {
	return fmt.Sprintf("Google Terms returned HTTP %d", e)
}

// GoogleCountryFailure returns a stable diagnostic code for display or storage.
func GoogleCountryFailure(err error) string {
	if err == nil {
		return ""
	}
	if errors.Is(err, ErrRoute) {
		return "route"
	}
	var timeout net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &timeout) && timeout.Timeout() {
		return "timeout"
	}
	var status googleCountryHTTPError
	if errors.As(err, &status) {
		if status == http.StatusTooManyRequests {
			return "rate_limited"
		}
		return "http"
	}
	if errors.Is(err, errGoogleCountryFormat) {
		return "format"
	}
	return "network"
}

// GoogleCountryChecked reports the anonymous country version of Google's
// Terms page on an already selected exit, after verifying the live tunnel.
// The byte count covers response body bytes read, including partial reads.
func GoogleCountryChecked(ctx context.Context, proxyURL string, timeout time.Duration, check RouteCheck) (country string, wireBytes int64, err error) {
	if !googleCountryLocalProxy(proxyURL) {
		return "", 0, fmt.Errorf("%w: Google country probe requires a loopback proxy with an explicit port", ErrRoute)
	}
	if check == nil {
		return "", 0, fmt.Errorf("%w: missing verifier", ErrRoute)
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	request, err := http.NewRequestWithContext(ctx, http.MethodGet, googleTermsURL, nil)
	if err != nil {
		return "", 0, err
	}
	connection, err := openTunnel(ctx, proxyURL, request.URL)
	if err != nil {
		return "", 0, fmt.Errorf("Google country tunnel: %w", err)
	}
	defer connection.Close()
	if err := verifyTunnel(ctx, connection, check); err != nil {
		return "", 0, err
	}

	request.Header.Set("Accept", "text/html")
	// Request gzip explicitly so the transport preserves the wire bytes.
	request.Header.Set("Accept-Encoding", "gzip")
	request.Header.Set("Cache-Control", "no-cache")
	client := clientForTunnel(connection)
	defer client.CloseIdleConnections()
	response, err := client.Do(request)
	if err != nil {
		return "", 0, fmt.Errorf("Google Terms request: %w", err)
	}
	defer response.Body.Close()
	return googleCountryResponse(response)
}

func googleCountryLocalProxy(raw string) bool {
	proxy, err := url.Parse(raw)
	if err != nil || proxy.Port() == "" || proxy.User != nil || proxy.RawQuery != "" || proxy.ForceQuery ||
		proxy.Fragment != "" || proxy.Path != "" && proxy.Path != "/" {
		return false
	}
	switch proxy.Scheme {
	case "http", "socks5", "socks5h":
		hostname := proxy.Hostname()
		return hostname == "localhost" || net.ParseIP(hostname).IsLoopback()
	default:
		return false
	}
}

func googleCountryResponse(response *http.Response) (country string, wireBytes int64, err error) {
	if response.StatusCode != http.StatusOK {
		return "", 0, googleCountryHTTPError(response.StatusCode)
	}
	mediaType, _, err := mime.ParseMediaType(response.Header.Get("Content-Type"))
	if err != nil || mediaType != "text/html" {
		return "", 0, fmt.Errorf("%w: unsupported content type", errGoogleCountryFormat)
	}
	if response.ContentLength > googleCountryMaxWire {
		return "", 0, fmt.Errorf("%w: response exceeds its transfer limit", errGoogleCountryFormat)
	}
	encoding := strings.ToLower(strings.TrimSpace(strings.Join(response.Header.Values("Content-Encoding"), ",")))
	if encoding != "" && encoding != "identity" && encoding != "gzip" {
		return "", 0, fmt.Errorf("%w: unsupported content encoding", errGoogleCountryFormat)
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, GoogleCountryReadLimit))
	wireBytes = int64(len(body))
	if err != nil {
		return "", wireBytes, fmt.Errorf("read Google Terms response: %w", err)
	}
	if wireBytes > googleCountryMaxWire {
		return "", wireBytes, fmt.Errorf("%w: response exceeds its transfer limit", errGoogleCountryFormat)
	}
	if encoding == "gzip" {
		decoded, err := gzip.NewReader(bytes.NewReader(body))
		if err != nil {
			return "", wireBytes, fmt.Errorf("%w: invalid gzip", errGoogleCountryFormat)
		}
		defer decoded.Close()
		body, err = io.ReadAll(io.LimitReader(decoded, googleCountryMaxBody+1))
		if err != nil {
			return "", wireBytes, fmt.Errorf("%w: invalid gzip", errGoogleCountryFormat)
		}
	}
	if len(body) > googleCountryMaxBody {
		return "", wireBytes, fmt.Errorf("%w: response exceeds its decompression limit", errGoogleCountryFormat)
	}
	country, err = parseGoogleCountry(string(body))
	return country, wireBytes, err
}

type googleTermsTag struct {
	name       string
	start, end int
}

var googleTermsTagPattern = regexp.MustCompile("(?is)^<(/?[a-z][a-z0-9:-]*)(?:[\\s/](?:[^<>\"']|\"[^\"]*\"|'[^']*')*)?>")

var googleTermsRawEnd = func() map[string]*regexp.Regexp {
	patterns := make(map[string]*regexp.Regexp)
	for _, tag := range []string{"script", "style", "title", "textarea", "template", "noscript", "iframe", "xmp", "noembed", "noframes"} {
		patterns[tag] = regexp.MustCompile("(?i)</" + tag + "[\\t\\r\\n\\f ]*>")
	}
	return patterns
}()

// googleTermsTags keeps attribute values and raw HTML content opaque.
// Its offsets let the caller validate the exact text between structural tags.
func googleTermsTags(document string) ([]googleTermsTag, string, error) {
	var tags []googleTermsTag
	var title string
	for offset := 0; offset < len(document); {
		next := strings.IndexByte(document[offset:], '<')
		if next < 0 {
			break
		}
		start := offset + next
		offset = start + 1
		if strings.HasPrefix(document[start:], "<!--") {
			end := strings.Index(document[start+4:], "-->")
			if end < 0 {
				return nil, "", errGoogleCountryField
			}
			offset = start + 4 + end + 3
			continue
		}
		match := googleTermsTagPattern.FindStringSubmatchIndex(document[start:])
		if match == nil {
			continue
		}
		name := strings.ToLower(document[start+match[2] : start+match[3]])
		offset = start + match[1]
		if name == "plaintext" {
			return nil, "", errGoogleCountryField
		}
		if closer := googleTermsRawEnd[name]; closer != nil {
			end := closer.FindStringIndex(document[offset:])
			if end == nil {
				return nil, "", errGoogleCountryField
			}
			if name == "title" {
				if title != "" {
					return nil, "", errGoogleCountryField
				}
				title = googleTermsText(document[offset : offset+end[0]])
			}
			offset += end[1]
		}
		tags = append(tags, googleTermsTag{name: name, start: start, end: offset})
	}
	return tags, title, nil
}

func parseGoogleCountry(document string) (string, error) {
	if !utf8.ValidString(document) {
		return "", errGoogleCountryField
	}
	tags, title, err := googleTermsTags(document)
	if err != nil || !strings.HasPrefix(title, "Google Terms of Service – ") {
		return "", errGoogleCountryField
	}

	var country string
	var footnote, bodyClosed, complete bool
	for index, tag := range tags {
		switch tag.name {
		case "a":
			element := document[tag.start:tag.end]
			href, named, valid := googleTermsAttributes(element, "href", "data-name")
			if named != "country-version" && !strings.Contains(href, "#footnote-country-version") {
				continue
			}
			if country != "" || !valid || !googleCountryParagraph(document, tags, index) ||
				href != "/terms?hl=en#footnote-country-version" || named != "country-version" {
				return "", errGoogleCountryField
			}
			label := googleTermsText(document[tag.end:tags[index+1].start])
			if label != "Country version:" {
				return "", errGoogleCountryField
			}
			country = googleTermsText(document[tags[index+1].end:tags[index+2].start])
			if country == "" {
				return "", errGoogleCountryField
			}
		case "h3":
			id, _, valid := googleTermsAttributes(document[tag.start:tag.end], "id", "")
			if id == "footnote-country-version" && valid && country != "" {
				footnote = true
			}
		case "/body":
			bodyClosed = footnote
		case "/html":
			complete = bodyClosed
		}
	}
	if !complete {
		return "", errGoogleCountryField
	}
	code, recognized := googleTermsCountryCodes[country]
	if !recognized {
		return "", errGoogleCountryField
	}
	return code, nil
}

var googleTermsCountryCodes = map[string]string{
	"Australia":      "AU",
	"Canada":         "CA",
	"China":          "CN",
	"Germany":        "DE",
	"Hong Kong":      "HK",
	"Iran":           "IR",
	"Japan":          "JP",
	"Singapore":      "SG",
	"South Korea":    "KR",
	"Taiwan":         "TW",
	"United Kingdom": "GB",
	"United States":  "US",
}

func googleCountryParagraph(document string, tags []googleTermsTag, index int) bool {
	if index == 0 || index+2 >= len(tags) {
		return false
	}
	previous, anchorClose, paragraphClose := tags[index-1], tags[index+1], tags[index+2]
	return previous.name == "p" && anchorClose.name == "/a" && paragraphClose.name == "/p" &&
		strings.TrimSpace(document[previous.end:tags[index].start]) == ""
}

func googleTermsAttributes(element, first, second string) (a, b string, valid bool) {
	decoder := xml.NewDecoder(strings.NewReader(element))
	decoder.Strict = false
	token, err := decoder.RawToken()
	if err != nil {
		return "", "", false
	}
	start, ok := token.(xml.StartElement)
	if !ok {
		return "", "", false
	}
	valid = true
	var foundFirst, foundSecond bool
	for _, attr := range start.Attr {
		if attr.Name.Space != "" {
			continue
		}
		switch strings.ToLower(attr.Name.Local) {
		case first:
			valid = valid && !foundFirst
			foundFirst = true
			a = attr.Value
		case second:
			valid = valid && !foundSecond
			foundSecond = true
			b = attr.Value
		}
	}
	return a, b, valid
}

func googleTermsText(value string) string {
	return strings.Join(strings.Fields(html.UnescapeString(value)), " ")
}
