package probe

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/url"
	"strings"
	"time"
)

// An IdleTunnel is borrowed from the isolated selector only until the
// established TCP connection is verified. Restore the selector before Run.
type IdleOptions struct {
	Idle, PingInterval, Timeout time.Duration
	MaxBytes                    int64
	RootCAs                     *x509.CertPool
}
type IdleTunnel struct {
	net.Conn
	options IdleOptions
	host    string
	used    int64
}

type IdleResult struct {
	Outcome     string
	IdleElapsed time.Duration
	Bytes       int64
}

const idlePreface = "PRI * HTTP/2.0\r\n\r\nSM\r\n\r\n"
const maxIdleFrame = 16384

var errIdleGoAway = errors.New("peer sent GOAWAY")
var errIdleBudget = errors.New("idle probe byte limit")
var errIdleProtocol = errors.New("invalid HTTP/2 control frame")
var errIdleUnsupported = errors.New("requires HTTP/2 without server keepalive")

func OpenIdle(ctx context.Context, proxyURL, origin string, o IdleOptions, check RouteCheck) (*IdleTunnel, error) {
	u, err := url.Parse(origin)
	if err != nil || proxyURL == "" || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "" && u.Path != "/" || o.Idle <= 0 || o.Idle > 10*time.Minute || o.PingInterval < 0 || o.PingInterval >= o.Idle || o.Timeout <= 0 || o.Timeout > time.Minute || o.MaxBytes <= 0 {
		return nil, errors.New("invalid idle probe settings")
	}
	ctx, cancel := context.WithTimeout(ctx, o.Timeout)
	defer cancel()
	raw, err := openTunnel(ctx, proxyURL, u)
	if err != nil {
		return nil, err
	}
	if err := verifyTunnel(ctx, raw, check); err != nil {
		_ = raw.Close()
		return nil, err
	}
	return &IdleTunnel{Conn: raw, options: o, host: u.Hostname()}, nil
}

// Count both directions of the verified tunnel, including TLS; the
// local controller and loopback CONNECT/SOCKS exchange are not billed.
func (t *IdleTunnel) Read(b []byte) (int, error) {
	left := t.options.MaxBytes - t.used
	if left <= 0 {
		return 0, errIdleBudget
	}
	n, e := t.Conn.Read(b[:min(int64(len(b)), left)])
	t.used += int64(n)
	return n, e
}

func (t *IdleTunnel) Write(b []byte) (int, error) {
	if int64(len(b)) > t.options.MaxBytes-t.used {
		return 0, errIdleBudget
	}
	n, e := t.Conn.Write(b)
	t.used += int64(n)
	return n, e
}

func idleTimeout(err error) bool { var ne net.Error; return errors.As(err, &ne) && ne.Timeout() }

// Run uses the same socket throughout. A clean and an unclean EOF are both
// reported as "closed": neither identifies the machine that closed the path.
func (t *IdleTunnel) Run(parent context.Context) IdleResult {
	o := t.options
	ctx, cancel := context.WithTimeout(parent, o.Idle+3*o.Timeout)
	defer cancel()
	defer t.Close()
	stop := context.AfterFunc(ctx, func() { _ = t.Conn.Close() })
	defer stop()
	var started time.Time
	err := t.exchange(ctx, &started)
	r := IdleResult{Outcome: "ok", Bytes: t.used}
	if !started.IsZero() {
		r.IdleElapsed = time.Since(started)
	}
	switch {
	case errors.Is(ctx.Err(), context.Canceled):
		r.Outcome = "canceled"
	case ctx.Err() != nil || idleTimeout(err):
		r.Outcome = "timeout"
	case errors.Is(err, errIdleBudget):
		r.Outcome = "budget"
	case errors.Is(err, errIdleGoAway):
		r.Outcome = "goaway"
	case errors.Is(err, errIdleUnsupported):
		r.Outcome = "unsupported"
	case errors.Is(err, errIdleProtocol):
		r.Outcome = "protocol"
	case err != nil && (strings.Contains(err.Error(), "bad record MAC") || strings.Contains(err.Error(), "record layer failure")):
		r.Outcome = "tls_record"
	case err != nil && started.IsZero():
		r.Outcome = "dial"
	case err != nil:
		r.Outcome = "closed"
	}
	return r
}

func (t *IdleTunnel) exchange(ctx context.Context, started *time.Time) error {
	o := t.options
	if err := t.SetDeadline(time.Now().Add(o.Timeout)); err != nil {
		return err
	}
	conn := tls.Client(t, &tls.Config{ServerName: t.host, RootCAs: o.RootCAs, MinVersion: tls.VersionTLS13, NextProtos: []string{"h2"}})
	if err := conn.HandshakeContext(ctx); err != nil {
		return err
	}
	if conn.ConnectionState().NegotiatedProtocol != "h2" {
		return errIdleUnsupported
	}
	if _, err := io.WriteString(conn, idlePreface); err != nil {
		return err
	}
	if err := idleWriteFrame(conn, 4, 0, nil); err != nil {
		return err
	}
	reader := bufio.NewReaderSize(conn, maxIdleFrame+9)
	kind, flags, body, err := idleReadFrame(reader)
	if err != nil {
		return err
	}
	if kind != 4 || flags&1 != 0 || len(body)%6 != 0 {
		return errIdleProtocol
	}
	if err = idleWriteFrame(conn, 4, 1, nil); err != nil {
		return err
	}
	var seq uint64
	ping := func() error {
		seq++
		var data [8]byte
		binary.BigEndian.PutUint64(data[:], seq)
		if err := idleWriteFrame(conn, 6, 0, data[:]); err != nil {
			return err
		}
		for {
			kind, flags, body, err := idleReadFrame(reader)
			if err != nil {
				return err
			}
			if kind == 6 && flags&1 != 0 && len(body) == 8 && binary.BigEndian.Uint64(body) == seq {
				return nil
			}
			if err := idleControlFrame(conn, kind, flags, body, false); err != nil {
				return err
			}
		}
	}
	if err = ping(); err != nil {
		return err
	}
	*started = time.Now()
	end := started.Add(o.Idle)
	for {
		wake := end
		if next := time.Now().Add(o.PingInterval); o.PingInterval > 0 && next.Before(end) {
			wake = next
		}
		if err = conn.SetDeadline(wake); err != nil {
			return err
		}
		for {
			kind, flags, body, err = idleReadFrame(reader)
			if idleTimeout(err) {
				break
			}
			if err != nil {
				return err
			}
			if err = idleControlFrame(conn, kind, flags, body, true); err != nil {
				return err
			}
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = conn.SetDeadline(time.Now().Add(o.Timeout)); err != nil {
			return err
		}
		if err = ping(); err != nil {
			return err
		}
		if !wake.Before(end) {
			return nil
		}
	}
}

func idleWriteFrame(w io.Writer, kind, flags byte, body []byte) error {
	// We send only empty SETTINGS, SETTINGS ACK and 8-byte PING/ACK.
	var packet [17]byte
	if len(body) > 8 {
		return errIdleProtocol
	}
	packet[2], packet[3], packet[4] = byte(len(body)), kind, flags
	copy(packet[9:], body)
	n, err := w.Write(packet[:9+len(body)])
	if err == nil && n != 9+len(body) {
		return io.ErrShortWrite
	}
	return err
}

// Peek so a deadline between header and payload never discards a partial frame.
func idleReadFrame(r *bufio.Reader) (byte, byte, []byte, error) {
	h, err := r.Peek(9)
	if err != nil {
		return 0, 0, nil, err
	}
	size := int(h[0])<<16 | int(h[1])<<8 | int(h[2])
	kind, flags := h[3], h[4]
	if size > maxIdleFrame || kind <= 9 && binary.BigEndian.Uint32(h[5:9])&0x7fffffff != 0 {
		return 0, 0, nil, errIdleProtocol
	}
	packet, err := r.Peek(9 + size)
	if err != nil {
		return 0, 0, nil, err
	}
	_, err = r.Discard(9 + size)
	return kind, flags, packet[9:], err
}

func idleControlFrame(w io.Writer, kind, flags byte, body []byte, quiet bool) error {
	switch kind {
	case 4: // SETTINGS
		if len(body)%6 != 0 || flags&1 != 0 && len(body) != 0 {
			return errIdleProtocol
		}
		if flags&1 == 0 {
			if quiet {
				return errIdleUnsupported
			}
			return idleWriteFrame(w, 4, 1, nil)
		}
	case 6: // PING
		if len(body) != 8 {
			return errIdleProtocol
		}
		if flags&1 == 0 {
			if quiet {
				return errIdleUnsupported
			}
			return idleWriteFrame(w, 6, 1, body)
		}
	case 7:
		if len(body) < 8 {
			return errIdleProtocol
		}
		return errIdleGoAway
	case 8:
		if len(body) != 4 || binary.BigEndian.Uint32(body)&0x7fffffff == 0 {
			return errIdleProtocol
		}
	case 0, 1, 2, 3, 5, 9:
		return errIdleProtocol // the test never opens an application stream
	}
	return nil
}
