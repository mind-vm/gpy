package wire

import (
	"bufio"
	"bytes"
	"math"
	"math/big"
	"reflect"
	"testing"
	"time"
)

func TestRoundTrip(t *testing.T) {
	big1, _ := new(big.Int).SetString("-123456789012345678901234567890", 10)
	for _, v := range []any{nil, true, false, int64(-5), int64(math.MaxInt64), 1.5, math.Inf(-1), "häß", []byte{0, 255}, big1,
		time.Date(2024, 5, 1, 2, 3, 4, 5000, time.UTC), 3 * time.Second, []any{int64(1), []any{}, map[string]any{"a": nil}}, map[string]any{"x": "y"}} {
		b, err := Append(nil, v)
		if err != nil {
			t.Fatal(err)
		}
		g, err := Decode(b, false)
		if err != nil || !reflect.DeepEqual(g, v) {
			t.Errorf("%#v -> %#v, %v", v, g, err)
		}
	}
}

func FuzzDecode(f *testing.F) {
	b, _ := Append(nil, []any{int64(1), "a", map[string]any{"b": 2.5}, time.Now(), big.NewInt(1)})
	f.Add(b)
	f.Add([]byte("l\xff\xff\xff\xff\x0f"))
	f.Fuzz(func(t *testing.T, b []byte) {
		Decode(b, false)
		if v, err := Decode(b, true); err == nil {
			if _, err := Append(nil, v); err != nil {
				t.Fatal(err)
			}
		}
		ReadFrame(bufio.NewReader(bytes.NewReader(b)), func() int64 { return 1 << 20 })
	})
}
