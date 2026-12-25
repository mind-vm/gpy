package vm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"reflect"
	"sort"
	"strings"
	"time"
)

// HostCall describes one call of a host function.
type HostCall struct {
	ID       int // 1-based position within the run
	Name     string
	Args     []any
	Kwargs   map[string]any
	Err      error
	Duration time.Duration
	// Sites are the places in the scripts from which the function was called:
	// first the call itself, then the call of the function it is in, and so on,
	// at most 16.
	Sites []Site
	// ArgsLeft is set in Result.HostCalls if the arguments were left out,
	// because those of the calls before already used up Limits.Exchange.
	ArgsLeft bool
}

// Site is the place of a call in a script. Line and Col count from 1, Col in
// bytes; it is where the name of the called function starts.
type Site struct {
	File      string
	Line, Col int
}

const maxSites = 16

func (vm *VM) sites() []Site {
	out := make([]Site, 0, 4)
	for i := vm.depth - 1; i >= 0 && len(out) < maxSites; i-- {
		f := vm.frames[i]
		if at := f.ip - 1; f.code != nil && at >= 0 && at < len(f.code.Lines) {
			out = append(out, Site{f.code.File, int(f.code.Lines[at]), int(f.code.Cols[at])})
		}
	}
	return out
}

// HostFunc is implemented by the embedding application.
type HostFunc func(ctx context.Context, call *HostCall) (any, error)

// RaiseError lets a host function choose the Python exception type.
type RaiseError struct{ Type, Msg string }

func (e *RaiseError) Error() string { return e.Type + ": " + e.Msg }

// Host wraps a host function. done is called after every call.
func Host(name string, fn HostFunc, done func(*HostCall)) Value {
	return obj(&Native{hdr: hdr{static}, name: name, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
		vm.hostCalls++
		if vm.lim.HostCalls > 0 && vm.hostCalls > vm.lim.HostCalls {
			return None, &LimitError{Kind: LimitHostCalls, Limit: int64(vm.lim.HostCalls)}
		}
		vm.force()
		if err := vm.checkpoint(); err != nil {
			return None, err
		}
		c := &HostCall{ID: vm.hostCalls, Name: name, Sites: vm.sites()}
		x := &exchange{vm: vm, left: vm.lim.Exchange}
		for _, v := range a {
			g, err := x.toGo(v)
			if err != nil {
				return None, err
			}
			c.Args = append(c.Args, g)
		}
		for i, n := range kw.names {
			g, err := x.toGo(kw.vals[i])
			if err != nil {
				return None, err
			}
			if c.Kwargs == nil {
				c.Kwargs = map[string]any{}
			}
			c.Kwargs[n] = g
		}
		t := time.Now()
		vm.waiting.Store(true)
		r, err := callHost(vm.ctx, fn, c)
		vm.waiting.Store(false)
		c.Duration = time.Since(t)
		c.Err = err
		vm.hostTime += c.Duration
		if done != nil {
			done(c)
		}
		if vm.ctx.Err() != nil {
			return None, &LimitError{Kind: LimitCanceled, Cause: vm.ctx.Err()}
		}
		if err != nil {
			var re *RaiseError
			if errors.As(err, &re) {
				if cl, ok := builtins[re.Type].ref.(*Class); ok && cl.exc {
					return None, vm.raise(cl, "%s", re.Msg)
				}
				return None, vm.raise(excRuntimeError, "%s", re.Msg)
			}
			return None, vm.raise(excRuntimeError, "%s: %s", name, err.Error())
		}
		return vm.FromGo(r)
	}})
}

// CallHost runs a host function and turns panics into errors.
func CallHost(ctx context.Context, fn HostFunc, c *HostCall) (any, error) {
	return callHost(ctx, fn, c)
}

func callHost(ctx context.Context, fn HostFunc, c *HostCall) (r any, err error) {
	defer func() {
		if p := recover(); p != nil {
			err = fmt.Errorf("host function failed")
			var pe *HostPanic
			if e, ok := p.(error); ok && errors.As(e, &pe) {
				err = pe
			}
			c.Err = fmt.Errorf("panic: %v", p)
		}
	}()
	return fn(ctx, c)
}

// HostPanic can be panicked with to pass a message to the script.
type HostPanic struct{ Msg string }

func (e *HostPanic) Error() string { return e.Msg }

type exchange struct {
	vm   *VM
	left int64
}

func (x *exchange) spend(n int) error {
	if err := x.vm.tick(); err != nil {
		return err
	}
	if x.left > 0 {
		if x.left -= int64(n); x.left <= 0 {
			x.left = -1
		}
	}
	if x.left < 0 {
		return x.vm.raise(excValueError, "value is too large to be passed to the host (limit %d bytes)", x.vm.lim.Exchange)
	}
	return nil
}

// ToGo converts a value to plain Go data: nil, bool, int64, *big.Int,
// float64, string, []byte, []any, map[string]any or time values.
func (vm *VM) ToGo(v Value) (any, error) {
	return (&exchange{vm: vm, left: vm.lim.Exchange}).toGo(v)
}

type goer interface{ toGo() any }

func (x *exchange) toGo(v Value) (any, error) {
	vm := x.vm
	if err := vm.enter(); err != nil {
		return nil, err
	}
	defer vm.leave()
	if err := x.spend(16); err != nil {
		return nil, err
	}
	seq := func(items []Value) (any, error) {
		out := make([]any, len(items))
		for i, y := range items {
			g, err := x.toGo(y)
			if err != nil {
				return nil, err
			}
			out[i] = g
		}
		return out, nil
	}
	switch o := v.ref.(type) {
	case nil, *noneTag:
		return nil, nil
	case *boolTag:
		return v.n != 0, nil
	case *intTag:
		return int64(v.n), nil
	case *floatTag:
		return v.f(), nil
	case *BigInt:
		return new(big.Int).Set(o.i), x.spend(o.i.BitLen() / 8)
	case *Str:
		return o.s, x.spend(len(o.s))
	case *Bytes:
		return append([]byte(nil), o.b...), x.spend(len(o.b))
	case *List:
		return seq(o.items)
	case *Tuple:
		if o.named != nil {
			m := make(map[string]any, len(o.items))
			for i, y := range o.items {
				g, err := x.toGo(y)
				if err != nil {
					return nil, err
				}
				m[o.named.named[i]] = g
			}
			return m, nil
		}
		return seq(o.items)
	case *Set, *Deque, *dictView, *Range:
		l, err := vm.collect(v)
		if err != nil {
			return nil, err
		}
		return seq(l.items)
	case *Dict:
		m := make(map[string]any, o.live)
		for _, e := range o.ents {
			if e.k.ref == nil {
				continue
			}
			k, ok := unwrapEnum(e.k).ref.(*Str)
			key := ""
			if ok {
				key = k.s
			} else {
				switch e.k.ref.(type) {
				case *intTag, *floatTag, *boolTag, *BigInt:
					s, err := vm.repr(e.k)
					if err != nil {
						return nil, err
					}
					key = s
				default:
					return nil, vm.raise(excTypeError, "dict keys passed to the host must be strings or numbers, not %s", typeName(e.k))
				}
			}
			g, err := x.toGo(e.v)
			if err != nil {
				return nil, err
			}
			m[key] = g
			if err := x.spend(len(key)); err != nil {
				return nil, err
			}
		}
		return m, nil
	case *Decimal:
		if err := x.spend(o.c.BitLen() / 3); err != nil { // about its digits
			return nil, err
		}
		return o.toGo(), nil
	case goer:
		return o.toGo(), nil
	case *Instance:
		if o.data.ref != nil {
			return x.toGo(o.data)
		}
		if o.cls.enum != nil {
			y, _ := o.getSlot("_value_")
			return x.toGo(y)
		}
		if o.cls.data != nil {
			m := map[string]any{}
			for _, f := range o.cls.data.fields {
				if y, ok := o.getSlot(f.name); ok {
					g, err := x.toGo(y)
					if err != nil {
						return nil, err
					}
					m[f.name] = g
				}
			}
			return m, nil
		}
		if o.exc != nil {
			return excLine(o), nil
		}
	}
	return nil, vm.raise(excTypeError, "cannot pass '%s' object to the host", typeName(v))
}

// ResultToGo converts the result of a run. Objects without a Go form are
// returned as their repr.
func (vm *VM) ResultToGo(v Value) (any, error) {
	g, err := vm.ToGo(v)
	if vm.isExc(err, excTypeError) || vm.isExc(err, excRecursionError) {
		s, err := vm.repr(v)
		if err == nil && vm.lim.Exchange > 0 && int64(len(s)) > vm.lim.Exchange {
			err = vm.raise(excValueError, "result is too large (limit %d bytes)", vm.lim.Exchange)
		}
		if err != nil {
			return nil, err
		}
		return s, nil
	}
	return g, err
}

// Ordered is a dict with a defined order, as received from another process.
type Ordered struct{ Keys, Vals []any }

var timeType = reflect.TypeFor[time.Time]()

// FromGo converts Go data to a value. Structs become dicts using their json
// field names.
func (vm *VM) FromGo(x any) (Value, error) {
	switch x := x.(type) {
	case nil:
		return None, nil
	case Value:
		return x, nil
	case bool:
		return Bool(x), nil
	case int:
		return Int(int64(x)), nil
	case int64:
		return Int(x), nil
	case float64:
		return Float(x), nil
	case string:
		if err := vm.reserve(int64(len(x))); err != nil {
			return None, err
		}
		return vm.str(strings.ToValidUTF8(x, "\uFFFD")), nil
	case []byte:
		if err := vm.reserve(int64(len(x))); err != nil {
			return None, err
		}
		return vm.bytes(append([]byte(nil), x...)), nil
	case *big.Int:
		if x == nil {
			return None, nil
		}
		return vm.bigInt(new(big.Int).Set(x)), nil
	case json.Number:
		if i, err := x.Int64(); err == nil {
			return Int(i), nil
		}
		f, err := x.Float64()
		return Float(f), err
	case time.Time:
		return vm.fromTime(x)
	case time.Duration:
		return Float(x.Seconds()), nil
	case *Ordered:
		if err := vm.enter(); err != nil {
			return None, err
		}
		defer vm.leave()
		d := vm.dict()
		defer vm.pin(obj(d))()
		for i := range x.Keys {
			k, err := vm.FromGo(x.Keys[i])
			if err != nil {
				return None, err
			}
			v, err := vm.FromGo(x.Vals[i])
			if err != nil {
				return None, err
			}
			if err := d.set(vm, k, v); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	}
	return vm.fromReflect(reflect.ValueOf(x))
}

func (vm *VM) fromReflect(r reflect.Value) (Value, error) {
	if err := vm.enter(); err != nil {
		return None, err
	}
	defer vm.leave()
	if err := vm.tick(); err != nil {
		return None, err
	}
	switch r.Kind() {
	case reflect.Pointer, reflect.Interface:
		if r.IsNil() {
			return None, nil
		}
		return vm.FromGo(r.Elem().Interface())
	case reflect.Bool:
		return Bool(r.Bool()), nil
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return Int(r.Int()), nil
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return vm.bigInt(new(big.Int).SetUint64(r.Uint())), nil
	case reflect.Float32, reflect.Float64:
		return Float(r.Float()), nil
	case reflect.String:
		return vm.FromGo(r.String())
	case reflect.Slice, reflect.Array:
		if err := vm.reserve(int64(24 * r.Len())); err != nil {
			return None, err
		}
		l := vm.list(make([]Value, 0, r.Len()))
		defer vm.pin(l)()
		for i := range r.Len() {
			v, err := vm.FromGo(r.Index(i).Interface())
			if err != nil {
				return None, err
			}
			if err := vm.push(l.ref.(*List), v); err != nil {
				return None, err
			}
		}
		return l, nil
	case reflect.Map:
		d := vm.dict()
		defer vm.pin(obj(d))()
		keys := r.MapKeys()
		if r.Type().Key().Kind() == reflect.String { // deterministic order
			sort.Slice(keys, func(i, j int) bool { return keys[i].String() < keys[j].String() })
		}
		for _, k := range keys {
			kv, err := vm.FromGo(k.Interface())
			if err != nil {
				return None, err
			}
			v, err := vm.FromGo(r.MapIndex(k).Interface())
			if err != nil {
				return None, err
			}
			if err := d.set(vm, kv, v); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	case reflect.Struct:
		d := vm.dict()
		defer vm.pin(obj(d))()
		return obj(d), vm.structFields(d, r)
	}
	return None, vm.raise(excTypeError, "host value of type %s cannot be used in a script", r.Type())
}

func (vm *VM) structFields(d *Dict, r reflect.Value) error {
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
		if f.Anonymous && name == "" && f.Type.Kind() == reflect.Struct && f.Type != timeType {
			if err := vm.structFields(d, r.Field(i)); err != nil {
				return err
			}
			continue
		}
		if name == "" {
			name = f.Name
		}
		if strings.Contains(opts, "omitempty") && r.Field(i).IsZero() {
			continue
		}
		v, err := vm.FromGo(r.Field(i).Interface())
		if err != nil {
			return err
		}
		if err := d.set(vm, vm.str(name), v); err != nil {
			return err
		}
	}
	return nil
}
