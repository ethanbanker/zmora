package webauthn

import (
	"encoding/binary"
	"errors"
)

// Only the CBOR an authenticator sends: whole numbers, bytes, text, lists, maps,
// true and false, all of a stated length.

var errCBOR = errors.New("the passkey data cannot be read")

const mostDeep = 6

// decode reads one value and returns what follows it. Whole numbers are int64,
// bytes []byte, text string, lists []any and maps map[any]any.
func decode(b []byte, deep int) (any, []byte, error) {
	if len(b) == 0 || deep > mostDeep {
		return nil, nil, errCBOR
	}
	major, info := b[0]>>5, b[0]&31
	b = b[1:]
	var n uint64
	switch size := map[byte]int{24: 1, 25: 2, 26: 4, 27: 8}[info]; {
	case info < 24:
		n = uint64(info)
	case size == 0 || len(b) < size:
		return nil, nil, errCBOR
	default:
		n = binary.BigEndian.Uint64(append(make([]byte, 8-size), b[:size]...))
		b = b[size:]
	}
	switch major {
	case 0, 1:
		if n > 1<<62 {
			return nil, nil, errCBOR
		}
		if major == 1 {
			return -1 - int64(n), b, nil
		}
		return int64(n), b, nil
	case 2, 3:
		if n > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		if major == 3 {
			return string(b[:n]), b[n:], nil
		}
		return b[:n:n], b[n:], nil
	case 4:
		if n > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		var out []any
		for range n {
			var v any
			var err error
			if v, b, err = decode(b, deep+1); err != nil {
				return nil, nil, err
			}
			out = append(out, v)
		}
		return out, b, nil
	case 5:
		if n > uint64(len(b)) {
			return nil, nil, errCBOR
		}
		out := map[any]any{}
		for range n {
			var k, v any
			var err error
			if k, b, err = decode(b, deep+1); err != nil {
				return nil, nil, err
			}
			switch k.(type) {
			case int64, string:
			default:
				return nil, nil, errCBOR
			}
			if _, twice := out[k]; twice {
				return nil, nil, errCBOR
			}
			if v, b, err = decode(b, deep+1); err != nil {
				return nil, nil, err
			}
			out[k] = v
		}
		return out, b, nil
	case 7:
		if info == 20 || info == 21 {
			return info == 21, b, nil
		}
	}
	return nil, nil, errCBOR
}
