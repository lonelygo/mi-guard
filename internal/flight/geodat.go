package flight

import (
	"bytes"
	"cmp"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"os"
	"slices"
	"sort"
)

const (
	maxGeoDATBytes    = 128 << 20
	maxGeoDATEntries  = 4096
	maxGeoDATPrefixes = 2_500_000
)

var errGeoDAT = errors.New("invalid or unsupported geoip.dat")

type geoDATPrefix[T comparable] struct {
	network T
	code    [2]byte
}

// geoDAT is a compact, immutable index of country CIDRs from Mihomo's
// protobuf GeoIP.dat format. Entries are grouped by prefix length so a lookup
// can use longest-prefix matching without retaining the source file.
// Schema: https://github.com/MetaCubeX/mihomo/blob/v1.19.34/component/geodata/router/config.proto
type geoDAT struct {
	v4 [33][]geoDATPrefix[uint32]
	v6 [129][]geoDATPrefix[[16]byte]
}

func openGeoDAT(path string) (*geoDAT, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	stat, err := file.Stat()
	if err != nil {
		return nil, err
	}
	if !stat.Mode().IsRegular() || stat.Size() < 1 || stat.Size() > maxGeoDATBytes {
		return nil, errGeoDAT
	}
	data := make([]byte, int(stat.Size()))
	if _, err := io.ReadFull(file, data); err != nil {
		return nil, errGeoDAT
	}
	var extra [1]byte
	if n, err := file.Read(extra[:]); n != 0 || !errors.Is(err, io.EOF) {
		return nil, errGeoDAT
	}

	db := &geoDAT{}
	entries, prefixes := 0, 0
	err = walkProto(data, func(field int, wire int, payload []byte, _ uint64) error {
		if field != 1 {
			return nil
		}
		if wire != 2 || entries >= maxGeoDATEntries {
			return errGeoDAT
		}
		entries++
		count, err := db.addEntry(payload, maxGeoDATPrefixes-prefixes)
		prefixes += count
		return err
	})
	if err != nil || entries == 0 || prefixes == 0 {
		return nil, errGeoDAT
	}
	db.finish()
	return db, nil
}

func (d *geoDAT) addEntry(message []byte, remaining int) (int, error) {
	var code string
	reverse := false
	if err := walkProto(message, func(field int, wire int, payload []byte, value uint64) error {
		switch field {
		case 1:
			if wire != 2 {
				return errGeoDAT
			}
			code = ""
			if len(payload) == 2 {
				code = region(string(payload))
			}
		case 3:
			if wire != 0 || value > 1 {
				return errGeoDAT
			}
			reverse = reverse || value != 0
		}
		return nil
	}); err != nil {
		return 0, err
	}
	if code == "" || reverse {
		return 0, nil
	}
	label := [2]byte{code[0], code[1]}
	count := 0
	err := walkProto(message, func(field int, wire int, payload []byte, _ uint64) error {
		if field != 2 {
			return nil
		}
		if wire != 2 || count >= remaining {
			return errGeoDAT
		}
		ip, bits, err := decodeGeoCIDR(payload)
		if err != nil {
			return err
		}
		if ip.Is4() {
			a := ip.As4()
			network := binary.BigEndian.Uint32(a[:]) & (^uint32(0) << (32 - bits))
			d.v4[bits] = append(d.v4[bits], geoDATPrefix[uint32]{network, label})
		} else {
			network := ip.As16()
			maskIPv6(&network, bits)
			d.v6[bits] = append(d.v6[bits], geoDATPrefix[[16]byte]{network, label})
		}
		count++
		return nil
	})
	return count, err
}

func decodeGeoCIDR(message []byte) (netip.Addr, int, error) {
	var raw []byte
	var prefix uint64
	if err := walkProto(message, func(field int, wire int, payload []byte, value uint64) error {
		switch field {
		case 1:
			if wire != 2 || (len(payload) != 4 && len(payload) != 16) {
				return errGeoDAT
			}
			raw = payload
		case 2:
			if wire != 0 {
				return errGeoDAT
			}
			prefix = value
		}
		return nil
	}); err != nil || raw == nil || prefix > uint64(len(raw)*8) {
		return netip.Addr{}, 0, errGeoDAT
	}
	addr, ok := netip.AddrFromSlice(raw)
	if !ok {
		return netip.Addr{}, 0, errGeoDAT
	}
	if addr.Is4In6() && prefix >= 96 {
		return addr.Unmap(), int(prefix) - 96, nil
	}
	return addr, int(prefix), nil
}

func (d *geoDAT) finish() {
	for bits := range d.v4 {
		d.v4[bits] = indexPrefixes(d.v4[bits], cmp.Compare[uint32])
	}
	for bits := range d.v6 {
		d.v6[bits] = indexPrefixes(d.v6[bits], func(a, b [16]byte) int { return bytes.Compare(a[:], b[:]) })
	}
}

func indexPrefixes[T comparable](rows []geoDATPrefix[T], compare func(T, T) int) []geoDATPrefix[T] {
	slices.SortFunc(rows, func(a, b geoDATPrefix[T]) int { return compare(a.network, b.network) })
	out := rows[:0]
	for _, row := range rows {
		if len(out) == 0 || out[len(out)-1].network != row.network {
			out = append(out, row)
		} else if out[len(out)-1].code != row.code {
			out[len(out)-1].code = [2]byte{} // ambiguous at this prefix length
		}
	}
	return out
}

func (d *geoDAT) country(addr netip.Addr) string {
	if d == nil || !publicGeoAddr(addr) {
		return ""
	}
	addr = addr.Unmap()
	if addr.Is4() {
		a := addr.As4()
		value := binary.BigEndian.Uint32(a[:])
		for bits := 32; bits >= 0; bits-- {
			network := value & (^uint32(0) << (32 - bits))
			rows := d.v4[bits]
			i := sort.Search(len(rows), func(i int) bool { return rows[i].network >= network })
			if i < len(rows) && rows[i].network == network {
				return rows[i].region()
			}
		}
		return ""
	}
	value := addr.As16()
	for bits := 128; bits >= 0; bits-- {
		network := value
		maskIPv6(&network, bits)
		rows := d.v6[bits]
		i := sort.Search(len(rows), func(i int) bool { return bytes.Compare(rows[i].network[:], network[:]) >= 0 })
		if i < len(rows) && rows[i].network == network {
			return rows[i].region()
		}
	}
	return ""
}

func maskIPv6(addr *[16]byte, bits int) {
	whole, partial := bits/8, bits%8
	if partial != 0 {
		addr[whole] &= byte(0xff << (8 - partial))
		whole++
	}
	clear(addr[whole:])
}

func (p geoDATPrefix[T]) region() string {
	if p.code == [2]byte{} {
		return ""
	}
	return string(p.code[:])
}

// walkProto validates and visits a bounded protobuf message. It supports all
// non-group wire types so unknown fields can be skipped safely.
func walkProto(message []byte, visit func(field int, wire int, payload []byte, value uint64) error) error {
	for pos := 0; pos < len(message); {
		key, next, ok := protoVarint(message, pos)
		if !ok || key>>3 == 0 || key>>3 > (1<<29)-1 {
			return errGeoDAT
		}
		pos = next
		field, wire := int(key>>3), int(key&7)
		var payload []byte
		var value uint64
		ok = false
		switch wire {
		case 0:
			value, pos, ok = protoVarint(message, pos)
		case 1:
			if pos <= len(message)-8 {
				payload, pos, ok = message[pos:pos+8], pos+8, true
			}
		case 2:
			var length uint64
			length, pos, ok = protoVarint(message, pos)
			if ok && length <= uint64(len(message)-pos) {
				payload, pos = message[pos:pos+int(length)], pos+int(length)
			} else {
				ok = false
			}
		case 5:
			if pos <= len(message)-4 {
				payload, pos, ok = message[pos:pos+4], pos+4, true
			}
		default:
			return errGeoDAT
		}
		if !ok {
			return errGeoDAT
		}
		if err := visit(field, wire, payload, value); err != nil {
			return err
		}
	}
	return nil
}

func protoVarint(data []byte, pos int) (uint64, int, bool) {
	if pos < 0 || pos >= len(data) {
		return 0, 0, false
	}
	value, size := binary.Uvarint(data[pos:])
	if size <= 0 {
		return 0, 0, false
	}
	return value, pos + size, true
}
