// Package wire encodes plain values for the pipe between an application and
// its worker processes. The decoder trusts nothing: sizes and nesting are
// checked before memory is allocated.
package wire

import (
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"math/big"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/mind-vm/gpy/internal/vm"
)

const maxDepth = 500

// ErrData is returned for malformed input.
var ErrData = errors.New("malformed message")

// ErrSize is returned when a message exceeds its limit.
var ErrSize = errors.New("message too large")

// Append encodes v: nil, bool, integers, *big.Int, floats, strings, []byte,
// time.Time, time.Duration, slices, maps, structs (as ordered dicts by their
// json names) and pointers to these.
func Append(b []byte, v any) ([]byte, error) { return appendVal(b, v, 0) }

func str(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

func appendVal(b []byte, v any, depth int) ([]byte, error) {
	if depth > maxDepth {
		return nil, errors.New("value is nested too deeply")
	}
	switch v := v.(type) {
	case nil:
		return append(b, 'N'), nil
	case bool:
		if v {
			return append(b, 'T'), nil
		}
		return append(b, 'F'), nil
	case int:
		return binary.AppendVarint(append(b, 'i'), int64(v)), nil
	case int64:
		return binary.AppendVarint(append(b, 'i'), v), nil
	case float64:
		return binary.LittleEndian.AppendUint64(append(b, 'f'), math.Float64bits(v)), nil
	case string:
		return str(append(b, 's'), v), nil
	case []byte:
		return str(append(b, 'y'), string(v)), nil
	case *big.Int:
		if v == nil {
			return append(b, 'N'), nil
		}
		b = append(b, 'I', byte(v.Sign()+1))
		return str(b, string(v.Bytes())), nil
	case time.Duration:
		return binary.AppendVarint(append(b, 'd'), int64(v)), nil
	case time.Time:
		name, off := v.Zone()
		b = binary.AppendVarint(append(b, 't'), v.Unix())
		b = binary.AppendUvarint(b, uint64(v.Nanosecond()))
		b = binary.AppendVarint(b, int64(off))
		loc := v.Location().String()
		if loc == "Local" {
			loc = ""
		}
		return str(str(b, name), loc), nil
	case []any:
		b = binary.AppendUvarint(append(b, 'l'), uint64(len(v)))
		var err error
		for _, x := range v {
			if b, err = appendVal(b, x, depth+1); err != nil {
				return nil, err
			}
		}
		return b, nil
	case *vm.Ordered:
		return appendPairs(b, v.Keys, v.Vals, depth)
	case fmt.Stringer:
		if n, ok := v.(interface{ Int64() (int64, error) }); ok { // json.Number
			if i, err := n.Int64(); err == nil {
				return appendVal(b, i, depth)
			}
			if f, ok := v.(interface{ Float64() (float64, error) }); ok {
				x, err := f.Float64()
				if err != nil {
					return nil, err
				}
				return appendVal(b, x, depth)
			}
		}
	}
	r := reflect.ValueOf(v)
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface:
		if r.IsNil() {
			return append(b, 'N'), nil
		}
		return appendVal(b, r.Elem().Interface(), depth+1)
	case reflect.Bool:
		return appendVal(b, r.Bool(), depth)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return appendVal(b, r.Int(), depth)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return appendVal(b, new(big.Int).SetUint64(r.Uint()), depth)
	case reflect.Float32, reflect.Float64:
		return appendVal(b, r.Float(), depth)
	case reflect.String:
		return appendVal(b, r.String(), depth)
	case reflect.Slice, reflect.Array:
		b = binary.AppendUvarint(append(b, 'l'), uint64(r.Len()))
		var err error
		for i := range r.Len() {
			if b, err = appendVal(b, r.Index(i).Interface(), depth+1); err != nil {
				return nil, err
			}
		}
		return b, nil
	case reflect.Map:
		ks := r.MapKeys()
		if r.Type().Key().Kind() == reflect.String {
			sort.Slice(ks, func(i, j int) bool { return ks[i].String() < ks[j].String() })
		}
		keys, vals := make([]any, len(ks)), make([]any, len(ks))
		for i, k := range ks {
			keys[i], vals[i] = k.Interface(), r.MapIndex(k).Interface()
		}
		return appendPairs(b, keys, vals, depth)
	case reflect.Struct:
		var keys, vals []any
		fields(r, &keys, &vals)
		return appendPairs(b, keys, vals, depth)
	}
	return nil, fmt.Errorf("value of type %T cannot be passed to a script", v)
}

func appendPairs(b []byte, keys, vals []any, depth int) ([]byte, error) {
	b = binary.AppendUvarint(append(b, 'm'), uint64(len(keys)))
	var err error
	for i := range keys {
		if b, err = appendVal(b, keys[i], depth+1); err != nil {
			return nil, err
		}
		if b, err = appendVal(b, vals[i], depth+1); err != nil {
			return nil, err
		}
	}
	return b, nil
}

func fields(r reflect.Value, keys, vals *[]any) {
	t := r.Type()
	for i := range t.NumField() {
		f := t.Field(i)
		if !f.IsExported() {
			continue
		}
		name, opts, _ := strings.Cut(f.Tag.Get("json"), ",")
		if name == "-" {
			continue
		}
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct && f.Type != reflect.TypeFor[time.Time]() {
			fields(r.Field(i), keys, vals)
			continue
		}
		if name == "" {
			name = f.Name
		}
		if strings.Contains(opts, "omitempty") && r.Field(i).IsZero() {
			continue
		}
		*keys, *vals = append(*keys, name), append(*vals, r.Field(i).Interface())
	}
}

type decoder struct {
	b       []byte
	ordered bool
	depth   int
	zones   map[string]*time.Location // nil for names that are no zone
}

// maxZones is the number of different time zones read for one message. There
// are fewer real ones; further names are only offsets.
const maxZones = 1000

// zone loads a time zone once per message: loading takes longer and more
// memory than a value may cost its sender.
func (d *decoder) zone(name string) *time.Location {
	l, ok := d.zones[name]
	if !ok && name != "" && len(d.zones) < maxZones {
		if z, err := time.LoadLocation(name); err == nil {
			l = z
		}
		if d.zones == nil {
			d.zones = map[string]*time.Location{}
		}
		d.zones[name] = l
	}
	return l
}

// Decode decodes one value. Dicts become map[string]any or, if ordered is
// set, *vm.Ordered.
func Decode(b []byte, ordered bool) (v any, err error) {
	d := &decoder{b: b, ordered: ordered}
	if v, err = d.val(); err == nil && len(d.b) > 0 {
		return nil, ErrData
	}
	return v, err
}

func (d *decoder) uvarint() (uint64, error) {
	v, n := binary.Uvarint(d.b)
	if n <= 0 {
		return 0, ErrData
	}
	d.b = d.b[n:]
	return v, nil
}
func (d *decoder) varint() (int64, error) {
	v, n := binary.Varint(d.b)
	if n <= 0 {
		return 0, ErrData
	}
	d.b = d.b[n:]
	return v, nil
}

// count reads a number of items of at least min bytes each.
func (d *decoder) count(min int) (int, error) {
	n, err := d.uvarint()
	if err != nil || n > uint64(len(d.b)/min) {
		return 0, ErrData
	}
	return int(n), nil
}
func (d *decoder) str() (string, error) {
	n, err := d.count(1)
	if err != nil {
		return "", err
	}
	s := string(d.b[:n])
	d.b = d.b[n:]
	return s, nil
}

func (d *decoder) val() (any, error) {
	if len(d.b) == 0 || d.depth > maxDepth+10 {
		return nil, ErrData
	}
	d.depth++
	defer func() { d.depth-- }()
	tag := d.b[0]
	d.b = d.b[1:]
	switch tag {
	case 'N':
		return nil, nil
	case 'T':
		return true, nil
	case 'F':
		return false, nil
	case 'i':
		return d.varint()
	case 'd':
		n, err := d.varint()
		return time.Duration(n), err
	case 'f':
		if len(d.b) < 8 {
			return nil, ErrData
		}
		f := math.Float64frombits(binary.LittleEndian.Uint64(d.b))
		d.b = d.b[8:]
		return f, nil
	case 's':
		return d.str()
	case 'y':
		s, err := d.str()
		return []byte(s), err
	case 'I':
		if len(d.b) == 0 {
			return nil, ErrData
		}
		neg := d.b[0] == 0
		d.b = d.b[1:]
		s, err := d.str()
		if err != nil {
			return nil, err
		}
		n := new(big.Int).SetBytes([]byte(s))
		if neg {
			n.Neg(n)
		}
		return n, nil
	case 't':
		sec, err := d.varint()
		if err != nil {
			return nil, err
		}
		ns, err := d.uvarint()
		if err != nil {
			return nil, err
		}
		off, err := d.varint()
		if err != nil {
			return nil, err
		}
		name, err := d.str()
		if err != nil {
			return nil, err
		}
		locName, err := d.str()
		if err != nil || ns >= 1e9 || off < -86400 || off > 86400 {
			return nil, ErrData
		}
		loc := time.UTC
		if locName != "UTC" {
			if l := d.zone(locName); l != nil {
				loc = l
			} else if off != 0 || name != "UTC" {
				loc = time.FixedZone(name, int(off))
			}
		}
		return time.Unix(sec, int64(ns)).In(loc), nil
	case 'l':
		n, err := d.count(1)
		if err != nil {
			return nil, err
		}
		out := make([]any, 0, min(n, 1024))
		for range n {
			v, err := d.val()
			if err != nil {
				return nil, err
			}
			out = append(out, v)
		}
		return out, nil
	case 'm':
		n, err := d.count(2)
		if err != nil {
			return nil, err
		}
		if d.ordered {
			o := &vm.Ordered{}
			for range n {
				k, err := d.val()
				if err != nil {
					return nil, err
				}
				v, err := d.val()
				if err != nil {
					return nil, err
				}
				o.Keys, o.Vals = append(o.Keys, k), append(o.Vals, v)
			}
			return o, nil
		}
		m := make(map[string]any, min(n, 1024))
		for range n {
			k, err := d.val()
			if err != nil {
				return nil, err
			}
			s, ok := k.(string)
			if !ok {
				return nil, ErrData
			}
			if m[s], err = d.val(); err != nil {
				return nil, err
			}
		}
		return m, nil
	}
	return nil, ErrData
}

// WriteFrame writes a message type and its fields as one frame.
func WriteFrame(w io.Writer, kind byte, fields ...any) error {
	b := make([]byte, 5, 256)
	b[4] = kind
	b, err := Append(b, fields)
	if err != nil {
		return err
	}
	if len(b)-4 > math.MaxInt32 {
		return ErrSize
	}
	binary.LittleEndian.PutUint32(b, uint32(len(b)-4))
	_, err = w.Write(b)
	return err
}

// ReadFrame reads a frame of at most limit() bytes and returns its undecoded
// fields. The limit is asked for when the frame arrives.
func ReadFrame(r *bufio.Reader, limit func() int64) (kind byte, body []byte, err error) {
	var h [5]byte
	if _, err := io.ReadFull(r, h[:]); err != nil {
		return 0, nil, err
	}
	n := int(binary.LittleEndian.Uint32(h[:]))
	if n < 1 {
		return 0, nil, ErrData
	}
	if int64(n) > limit() {
		return 0, nil, ErrSize
	}
	n--
	// Grow with the data that really arrives.
	b := make([]byte, 0, min(n, 64<<10))
	for len(b) < n {
		k := min(n-len(b), max(len(b), 64<<10))
		at := len(b)
		b = append(b, make([]byte, k)...)
		if _, err := io.ReadFull(r, b[at:]); err != nil {
			return 0, nil, io.ErrUnexpectedEOF
		}
	}
	return h[4], b, nil
}

// Fields decodes the fields of a frame and checks their number.
func Fields(body []byte, n int, ordered bool) ([]any, error) {
	v, err := Decode(body, ordered)
	if err != nil {
		return nil, err
	}
	l, ok := v.([]any)
	if !ok || len(l) != n {
		return nil, ErrData
	}
	return l, nil
}
