package vm

import (
	"crypto/md5"
	"crypto/sha1"
	"crypto/sha256"
	"crypto/sha512"
	"embed"
	"encoding/base64"
	"fmt"
	"hash"
	"html"
	"math"
	"math/big"
	"strings"
	"sync"

	"github.com/mind-vm/gpy/internal/compile"
	"github.com/mind-vm/gpy/internal/syntax"
)

// Standard modules written in Python. They are compiled once per process.
//
//go:embed lib/*.py
var libFS embed.FS

var pylib = map[string]func() *progModule{}

func init() {
	files, _ := libFS.ReadDir("lib")
	for _, f := range files {
		name := strings.TrimSuffix(f.Name(), ".py")
		pylib[name] = sync.OnceValue(func() *progModule {
			src, _ := libFS.ReadFile("lib/" + name + ".py")
			m, err := syntax.Parse(name+".py", string(src))
			if err != nil {
				panic(err)
			}
			c, err := compile.Compile(m, name, false, false)
			if err != nil {
				panic(err)
			}
			return linkModule(c)
		})
	}

	initHashes()
}

type hasherObj struct {
	hdr
	name string
	h    hash.Hash
	mk   func() hash.Hash
	data []byte
}

var clsHash = newBuiltinClass("HASH", "_hashlib", clsObject)

func (*hasherObj) class() *Class     { return clsHash }
func (h *hasherObj) trace(t *tracer) { t.size += 200 }
func (h *hasherObj) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "name":
		return vm.str(h.name), true, nil
	case "digest_size":
		return Int(int64(h.h.Size())), true, nil
	case "block_size":
		return Int(int64(h.h.BlockSize())), true, nil
	}
	return Value{}, false, nil
}

func (vm *VM) bytesArg(v Value, what string) ([]byte, error) {
	b, ok := v.ref.(*Bytes)
	if !ok {
		if _, s := v.ref.(*Str); s && what == "hash" {
			return nil, vm.raise(excTypeError, "Strings must be encoded before hashing")
		}
		return nil, vm.raise(excTypeError, "a bytes-like object is required, not '%s'", typeName(v))
	}
	return b.b, vm.workCheck(len(b.b) / 64)
}

func initHashes() {
	fns := map[string]NativeFn{}
	algs := map[string]func() hash.Hash{"md5": md5.New, "sha1": sha1.New, "sha224": sha256.New224, "sha256": sha256.New, "sha384": sha512.New384, "sha512": sha512.New}
	create := func(vm *VM, name string, a []Value) (Value, error) {
		mk := algs[name]
		if mk == nil {
			return None, vm.raise(excValueError, "unsupported hash type %s", name)
		}
		vm.charge(300)
		h := &hasherObj{name: name, h: mk(), mk: mk}
		if len(a) > 0 {
			b, err := vm.bytesArg(a[0], "hash")
			if err != nil {
				return None, err
			}
			h.h.Write(b)
		}
		return obj(h), nil
	}
	for n := range algs {
		fns[n] = func(vm *VM, a []Value, kw KW) (Value, error) { return create(vm, n, a) }
	}
	fns["new"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 0 {
			return None, vm.raise(excTypeError, "new() missing required argument 'name'")
		}
		n, err := vm.strArg(a[0], "new()")
		if err != nil {
			return None, err
		}
		return create(vm, strings.ToLower(n), a[1:])
	}
	shared("hashlib", fns, nil)
	def(clsHash, map[string]NativeFn{
		"update": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "update() takes exactly one argument (%d given)", len(a)-1)
			}
			b, err := vm.bytesArg(a[1], "hash")
			if err != nil {
				return None, err
			}
			a[0].ref.(*hasherObj).h.Write(b)
			return None, nil
		},
		"digest": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.bytes(a[0].ref.(*hasherObj).h.Sum(nil)), nil },
		"hexdigest": func(vm *VM, a []Value, kw KW) (Value, error) {
			return vm.str(fmt.Sprintf("%x", a[0].ref.(*hasherObj).h.Sum(nil))), nil
		},
	})
	enc := func(e *base64.Encoding) NativeFn {
		return one(func(vm *VM, v Value) (Value, error) {
			b, err := vm.bytesArg(v, "")
			if err != nil {
				return None, err
			}
			if err := vm.reserve(int64(2 * len(b))); err != nil {
				return None, err
			}
			return vm.bytes([]byte(e.EncodeToString(b))), nil
		}, "b64encode")
	}
	dec := func(e *base64.Encoding) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 1 {
				return None, vm.raise(excTypeError, "b64decode() takes one argument (%d given)", len(a))
			}
			var s string
			if x, ok := a[0].ref.(*Str); ok {
				s = x.s
			} else {
				b, err := vm.bytesArg(a[0], "")
				if err != nil {
					return None, err
				}
				s = string(b)
			}
			if err := vm.reserve(int64(len(s))); err != nil {
				return None, err
			}
			b, err := e.DecodeString(strings.TrimSpace(s))
			if err != nil {
				return None, vm.raise(excValueError, "Incorrect padding or invalid base64 data")
			}
			return vm.bytes(b), nil
		}
	}
	shared("base64", map[string]NativeFn{"b64encode": enc(base64.StdEncoding), "b64decode": dec(base64.StdEncoding), "standard_b64encode": enc(base64.StdEncoding),
		"standard_b64decode": dec(base64.StdEncoding), "urlsafe_b64encode": enc(base64.URLEncoding), "urlsafe_b64decode": dec(base64.URLEncoding)}, nil)
	shared("html", map[string]NativeFn{
		"escape": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("escape", a, kw, &p, 1, "s", "quote"); err != nil {
				return None, err
			}
			s, err := vm.strArg(p[0], "escape()")
			if err != nil {
				return None, err
			}
			if err := vm.reserve(int64(6 * len(s))); err != nil {
				return None, err
			}
			r := []string{"&", "&amp;", "<", "&lt;", ">", "&gt;"}
			if p[1].ref == nil || p[1].n != 0 {
				r = append(r, "\"", "&quot;", "'", "&#x27;")
			}
			return vm.str(strings.NewReplacer(r...).Replace(s)), nil
		},
		"unescape": one(func(vm *VM, v Value) (Value, error) {
			s, err := vm.strArg(v, "unescape()")
			return vm.str(html.UnescapeString(s)), err
		}, "unescape"),
	}, nil)
}

// ratOf converts a number exactly.
func (vm *VM) ratOf(v Value) (*big.Rat, error) {
	if b := asBig(v); b != nil {
		return new(big.Rat).SetInt(b), nil
	}
	if _, ok := v.ref.(*floatTag); ok {
		if r := new(big.Rat).SetFloat64(v.f()); r != nil {
			return r, nil
		}
		return nil, vm.raise(excValueError, "cannot use nan or inf here")
	}
	return nil, vm.raise(excTypeError, "can't convert type '%s' to numerator/denominator", typeName(v))
}

// Exact arithmetic for the statistics module.
func init() {
	result := func(vm *VM, r *big.Rat, ints bool) Value {
		if ints && r.IsInt() {
			return vm.bigInt(new(big.Int).Set(r.Num()))
		}
		f, _ := r.Float64()
		return Float(f)
	}
	sums := func(vm *VM, v Value, center *big.Rat) (sum, sq *big.Rat, n int64, ints, special bool, err error) {
		sum, sq, ints = new(big.Rat), new(big.Rat), true
		err = vm.each(v, func(x Value) error {
			if _, ok := x.ref.(*floatTag); ok {
				ints = false
				if f := x.f(); math.IsNaN(f) || math.IsInf(f, 0) {
					special = true
					n++
					return nil
				}
			}
			r, err := vm.ratOf(x)
			if err != nil {
				return err
			}
			n++
			sum.Add(sum, r)
			if center != nil {
				r.Sub(r, center)
			}
			sq.Add(sq, new(big.Rat).Mul(r, r))
			if err := vm.bigSize(sq.Num().BitLen() + sq.Denom().BitLen()); err != nil {
				return err
			}
			return vm.workCheck(20 + sq.Denom().BitLen()/64)
		})
		return
	}
	shared("_statistics", map[string]NativeFn{
		"mean": one(func(vm *VM, v Value) (Value, error) {
			sum, _, n, ints, special, err := sums(vm, v, nil)
			if err != nil {
				return None, err
			}
			if special {
				s, err := vm.sum(v, Float(0))
				return Float(s.f() / float64(n)), err
			}
			return result(vm, sum.Quo(sum, new(big.Rat).SetInt64(n)), ints), nil
		}, "mean"),
		"variance": func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) < 3 {
				return None, vm.raise(excTypeError, "variance expects 3 arguments")
			}
			var center *big.Rat
			if !a[1].isNone() {
				c, err := vm.ratOf(a[1])
				if err != nil {
					return None, err
				}
				center = c
			}
			sum, sq, n, ints, special, err := sums(vm, a[0], center)
			if err != nil {
				return None, err
			}
			if special {
				return Float(math.NaN()), nil
			}
			if center == nil {
				sum.Mul(sum, sum)
				sq.Sub(sq, sum.Quo(sum, new(big.Rat).SetInt64(n)))
			}
			sq.Quo(sq, new(big.Rat).SetInt64(n-int64(a[2].n)))
			if len(a) > 3 {
				f := new(big.Float).SetPrec(300).SetRat(sq)
				r, _ := f.Sqrt(f).Float64()
				return Float(r), nil
			}
			return result(vm, sq, ints), nil
		},
	}, nil)
}
