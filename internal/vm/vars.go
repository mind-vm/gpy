package vm

import (
	"context"
	"encoding/binary"
	"errors"
	"math"
	"math/big"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Variables of a script are saved for the next one in a format of its own:
// unlike the values passed to host functions they keep their exact type, and
// two names for the same list still name one list afterwards.
//
//	version, names with a description, lost names with the reason,
//	one value per name
//
// Containers and strings are numbered in the order they start, 'r' refers
// back to one.

const varsVersion = 1

const (
	maxVarDepth  = 300
	maxLostNames = 200
)

// ErrVars is returned for saved variables that are damaged or come from an
// incompatible version.
var ErrVars = errors.New("gpy: saved variables are invalid")

// errKeep is the reason why a value cannot be saved.
type errKeep string

func (e errKeep) Error() string { return string(e) }

type varWriter struct {
	vm    *VM
	b     []byte
	max   int
	depth int
	ids   map[any]int // Object or string
	open  map[int]bool
	order []any
	names map[Value][2]string // module and name of what modules contain
}

func putStr(b []byte, s string) []byte {
	return append(binary.AppendUvarint(b, uint64(len(s))), s...)
}

// SaveVars encodes the global variables. Those that cannot be saved are
// recorded with the reason, together with the names lost earlier.
func (vm *VM) SaveVars() (b []byte, err error) {
	defer vm.guard(&err)
	gone := map[string]string{}
	for n, r := range vm.lost {
		gone[n] = r
	}
	vars := map[string]Value{}
	m := vm.modules["__main__"]
	for _, n := range vm.GlobalNames() {
		if strings.HasPrefix(n, "__") && strings.HasSuffix(n, "__") {
			continue
		}
		v, _ := m.get(n)
		if _, ok := v.ref.(*Native); ok && v == vm.opt.Globals[n] {
			continue // a function of the application, always there
		}
		vars[n] = v
	}
	return vm.saveVars(vars, gone), nil
}

// VarsPart selects variables from saved ones, see MergeVars.
type VarsPart struct {
	Vars  []byte
	Names []string // nil selects all
}

// MergeVars combines variables of several scripts. A name in a later part
// replaces the one before.
func MergeVars(parts []VarsPart, lim Limits) (b []byte, err error) {
	vm := New(Options{Limits: lim})
	defer vm.Close()
	defer vm.guard(&err)
	vm.prog = &Program{mods: map[string]*progModule{}}
	vm.begin(context.Background())
	defer vm.watch(context.Background())()
	vars, gone := map[string]Value{}, map[string]string{}
	all := vm.list(nil)
	defer vm.pin(all)()
	for _, p := range parts {
		have, lost, err := vm.loadVars(p.Vars)
		if err != nil {
			return nil, err
		}
		for n, v := range have {
			if p.Names == nil || slices.Contains(p.Names, n) {
				vars[n] = v
				delete(gone, n)
				if err := vm.push(all.ref.(*List), v); err != nil {
					return nil, err
				}
			}
		}
		for n, r := range lost {
			if p.Names == nil || slices.Contains(p.Names, n) {
				gone[n] = r
				delete(vars, n)
			}
		}
	}
	return vm.saveVars(vars, gone), nil
}

// saveVars encodes vars. It adds those that cannot be saved to gone.
func (vm *VM) saveVars(vars map[string]Value, gone map[string]string) []byte {
	limit := int64(1 << 29)
	for _, l := range []int64{vm.lim.Exchange, vm.lim.Memory} {
		if l > 0 {
			limit = min(limit, l)
		}
	}
	w := &varWriter{vm: vm, max: int(limit), ids: map[any]int{}, open: map[int]bool{}}
	all := make([]string, 0, len(vars))
	for n := range vars {
		all = append(all, n)
	}
	sort.Strings(all)
	var names, types []string
	for _, n := range all {
		v := vars[n]
		delete(gone, n)
		size, count := len(w.b), len(w.order)
		w.depth = 0
		if err := w.value(v); err != nil {
			gone[n] = err.Error()
			for _, k := range w.order[count:] {
				delete(w.open, w.ids[k])
				delete(w.ids, k)
			}
			w.b, w.order = w.b[:size], w.order[:count]
			continue
		}
		names, types = append(names, n), append(types, shorten(describe(v, 0)))
	}
	head := binary.AppendUvarint([]byte{varsVersion}, uint64(len(names)))
	for i, n := range names {
		head = putStr(putStr(head, n), types[i])
	}
	missing := make([]string, 0, len(gone))
	for n := range gone {
		missing = append(missing, n)
	}
	sort.Strings(missing)
	missing = missing[:min(len(missing), maxLostNames)]
	head = binary.AppendUvarint(head, uint64(len(missing)))
	for _, n := range missing {
		head = putStr(putStr(head, n), gone[n])
	}
	return append(head, w.b...)
}

// seen writes a reference if k was written before, otherwise it numbers k.
func (w *varWriter) seen(k any) (id int, done bool, err error) {
	if id, ok := w.ids[k]; ok {
		if w.open[id] {
			return 0, true, errKeep("contains itself")
		}
		w.b = binary.AppendUvarint(append(w.b, 'r'), uint64(id))
		return id, true, nil
	}
	id = len(w.order)
	w.ids[k] = id
	w.order = append(w.order, k)
	return id, false, nil
}

func (w *varWriter) str(s string) {
	if len(s) > 1 {
		if _, done, _ := w.seen(s); done {
			return
		}
	}
	w.b = putStr(append(w.b, 's'), s)
}

func (w *varWriter) items(tag byte, items []Value) error {
	w.b = binary.AppendUvarint(append(w.b, tag), uint64(len(items)))
	for _, x := range items {
		if err := w.value(x); err != nil {
			return err
		}
	}
	return nil
}

func (w *varWriter) big(i *big.Int) {
	w.b = putStr(append(w.b, byte(i.Sign()+1)), string(i.Bytes()))
}

func (w *varWriter) zone(z *Zone) {
	switch {
	case z == nil:
		w.b = append(w.b, 'N')
	case z == utcZone:
		w.b = append(w.b, 'U')
	case z.loc != nil:
		w.b = putStr(append(w.b, 'L'), z.name)
	default:
		w.b = putStr(binary.AppendVarint(append(w.b, 'O'), int64(z.off)), z.name)
	}
}

func (w *varWriter) value(v Value) error {
	if len(w.b) > w.max {
		return errKeep("too large")
	}
	if w.depth > maxVarDepth {
		return errKeep("nested too deeply")
	}
	w.depth++
	defer func() { w.depth-- }()
	switch o := v.ref.(type) {
	case *noneTag:
		w.b = append(w.b, 'N')
		return nil
	case *boolTag:
		if v.n != 0 {
			w.b = append(w.b, 'T')
		} else {
			w.b = append(w.b, 'F')
		}
		return nil
	case *intTag:
		w.b = binary.AppendVarint(append(w.b, 'i'), int64(v.n))
		return nil
	case *floatTag:
		w.b = binary.LittleEndian.AppendUint64(append(w.b, 'f'), math.Float64bits(v.f()))
		return nil
	case *BigInt:
		if o.i.BitLen()/8 > w.max-len(w.b) {
			return errKeep("too large")
		}
		w.b = append(w.b, 'I')
		w.big(o.i)
		return nil
	case *Str:
		if len(o.s) > w.max-len(w.b) {
			return errKeep("too large")
		}
		w.str(o.s)
		return nil
	case *Delta:
		w.b = binary.AppendVarint(append(w.b, 'e'), o.us)
		return nil
	case *Date:
		w.b = binary.AppendVarint(append(w.b, 'a'), o.t.Unix())
		return nil
	case *DateTime:
		w.b = binary.AppendVarint(append(w.b, 't'), o.t.UnixMicro())
		w.zone(o.tz)
		return nil
	case *Clock:
		w.b = binary.AppendVarint(append(w.b, 'c'), o.us)
		w.zone(o.tz)
		return nil
	case *Zone:
		w.b = append(w.b, 'z')
		w.zone(o)
		return nil
	case *Decimal:
		w.b = putStr(append(w.b, 'D'), o.text(false, true))
		return nil
	case *Range:
		w.b = append(w.b, 'R')
		for _, n := range []int64{o.start, o.stop, o.step} {
			w.b = binary.AppendVarint(w.b, n)
		}
		return nil
	case *Module:
		if o.name == "__main__" || w.vm.opt.Modules[o.name] == nil && !HasModule(o.name) {
			return errKeep("module")
		}
		w.b = putStr(append(w.b, 'M'), o.name)
		return nil
	case *Class, *Native, *Func:
		return w.imported(v)
	case *Instance:
		// Of a class from a builtin module, such as Fraction or BytesIO.
		if o.exc != nil || o.data.ref != nil || o.cls.enum != nil || o.cls.module == "__main__" || !HasModule(o.cls.module) {
			break
		}
		id, done, err := w.seen(o)
		if done || err != nil {
			return err
		}
		return w.container(o, id)
	case *Bytes, *List, *Tuple, *Set, *Dict, *Deque:
		id, done, err := w.seen(o)
		if done || err != nil {
			return err
		}
		return w.container(o, id)
	}
	return errKeep(typeName(v))
}

func (w *varWriter) container(o Object, id int) error {
	switch o := o.(type) {
	case *Instance:
		w.b = append(w.b, 'p')
		if err := w.imported(obj(o.cls)); err != nil {
			return errKeep(o.cls.name)
		}
		w.b = binary.AppendUvarint(w.b, uint64(len(o.shape.names)))
		for i, n := range o.shape.names {
			w.b = putStr(w.b, n)
			if o.slots[i].ref == nil {
				return errKeep(o.cls.name)
			}
			if err := w.value(o.slots[i]); err != nil {
				return err
			}
		}
	case *Bytes:
		if len(o.b) > w.max-len(w.b) {
			return errKeep("too large")
		}
		tag := byte('y')
		if o.mut {
			tag = 'Y'
		}
		w.b = putStr(append(w.b, tag), string(o.b))
	case *List:
		return w.items('l', o.items)
	case *Tuple:
		if o.named != nil {
			return errKeep(o.named.name)
		}
		// Only complete tuples and frozensets can be referred to.
		w.open[id] = true
		defer delete(w.open, id)
		return w.items('u', o.items)
	case *Set:
		tag := byte('S')
		if o.frozen {
			tag = 'Z'
			w.open[id] = true
			defer delete(w.open, id)
		}
		w.b = binary.AppendUvarint(append(w.b, tag), uint64(o.d.live))
		for _, e := range o.d.ents {
			if e.k.ref != nil {
				if err := w.value(e.k); err != nil {
					return err
				}
			}
		}
	case *Deque:
		w.b = binary.AppendVarint(append(w.b, 'q'), int64(o.maxlen))
		w.b = binary.AppendUvarint(w.b, uint64(o.n))
		for i := range o.n {
			if err := w.value(*o.at(i)); err != nil {
				return err
			}
		}
	case *Dict:
		switch o.cls {
		case clsDict:
			w.b = append(w.b, 'd')
		case clsCounter:
			w.b = append(w.b, 'C')
		case clsOrderedDict:
			w.b = append(w.b, 'o')
		case clsDefaultDict:
			w.b = append(w.b, 'v')
			f := orNone(o.factory)
			if err := w.value(f); err != nil {
				return errKeep("defaultdict with a function of the script")
			}
		default:
			return errKeep(o.cls.name)
		}
		w.b = binary.AppendUvarint(w.b, uint64(o.live))
		for _, e := range o.ents {
			if e.k.ref == nil {
				continue
			}
			if err := w.value(e.k); err != nil {
				return err
			}
			if err := w.value(e.v); err != nil {
				return err
			}
		}
	}
	return nil
}

// imported writes the name of something that comes from a module, as in
// "from collections import Counter", or of a builtin.
func (w *varWriter) imported(v Value) error {
	name := ""
	switch o := v.ref.(type) {
	case *Class:
		if o.user && o.module == "__main__" {
			return errKeep("class")
		}
		name = o.name
	case *Native:
		name = o.name
	}
	if b, ok := builtins[name]; ok && b == v {
		w.b = putStr(append(w.b, 'B'), name)
		return nil
	}
	if w.names == nil {
		w.names = map[Value][2]string{}
		mods := make([]string, 0, len(w.vm.modules))
		for n := range w.vm.modules {
			if w.vm.opt.Modules[n] != nil || HasModule(n) {
				mods = append(mods, n)
			}
		}
		sort.Strings(mods)
		for _, mod := range mods {
			m := w.vm.modules[mod]
			for _, n := range moduleNames(m) {
				if x, ok := m.get(n); ok && w.names[x][0] == "" {
					w.names[x] = [2]string{mod, n}
				}
			}
		}
	}
	if n := w.names[v]; n[0] != "" {
		w.b = putStr(putStr(append(w.b, 'A'), n[0]), n[1])
		return nil
	}
	return errKeep(typeName(v))
}

// maxZones is more than the number of time zones there are.
const maxZones = 1000

type varReader struct {
	vm    *VM
	b     []byte
	depth int
	objs  []Value // unbound while a tuple is not complete
	zones map[string]*Zone
}

func (r *varReader) byte() (byte, error) {
	if len(r.b) == 0 {
		return 0, ErrVars
	}
	c := r.b[0]
	r.b = r.b[1:]
	return c, nil
}
func (r *varReader) uint() (uint64, error) {
	n, k := binary.Uvarint(r.b)
	if k <= 0 {
		return 0, ErrVars
	}
	r.b = r.b[k:]
	return n, nil
}
func (r *varReader) int() (int64, error) {
	n, k := binary.Varint(r.b)
	if k <= 0 {
		return 0, ErrVars
	}
	r.b = r.b[k:]
	return n, nil
}

// count reads a number of items that take at least a byte each.
func (r *varReader) count() (int, error) {
	n, err := r.uint()
	if err != nil || n > uint64(len(r.b)) {
		return 0, ErrVars
	}
	return int(n), nil
}
func (r *varReader) str() (string, error) {
	n, err := r.count()
	if err != nil {
		return "", err
	}
	s := string(r.b[:n])
	r.b = r.b[n:]
	return s, nil
}
func (r *varReader) text() (string, error) {
	s, err := r.str()
	if err == nil && !utf8.ValidString(s) {
		err = ErrVars
	}
	return s, err
}

// VarNames reads the names in saved variables, and those that were lost
// with the reason. No data at all means no variables.
func VarNames(b []byte) (names []string, lost map[string]string, err error) {
	names, _, lost, _, err = varHead(b)
	return
}

// VarTypes reads the names in saved variables and what each one holds.
func VarTypes(b []byte) (names, types []string, err error) {
	names, types, _, _, err = varHead(b)
	return
}

// describe names the type of a value and what is in it, without any data
// except the keys of small dicts.
func describe(v Value, depth int) string {
	of := func(name string, n int, items ...Value) string {
		if n == 0 {
			return "empty " + name
		}
		if depth < 3 {
			var in []string
			for _, x := range items {
				in = append(in, describe(x, depth+1))
			}
			name += "[" + strings.Join(in, ", ") + "]"
		}
		return name + " (" + strconv.Itoa(n) + ")"
	}
	switch o := v.ref.(type) {
	case *List:
		if len(o.items) > 0 {
			return of("list", len(o.items), o.items[0])
		}
		return of("list", 0)
	case *Set:
		for _, e := range o.d.ents {
			if e.k.ref != nil {
				return of(typeName(v), o.d.live, e.k)
			}
		}
		return of(typeName(v), 0)
	case *Deque:
		return typeName(v) + " (" + strconv.Itoa(o.n) + ")"
	case *Tuple:
		if len(o.items) <= 6 && depth < 3 {
			var in []string
			for _, x := range o.items {
				in = append(in, describe(x, depth+1))
			}
			return "(" + strings.Join(in, ", ") + ")"
		}
		return of("tuple", len(o.items), o.items[0])
	case *Dict:
		record := o.cls == clsDict && o.live > 0 && o.live <= 12 && depth < 3
		var in []string
		var first entry
		for _, e := range o.ents {
			if e.k.ref == nil {
				continue
			}
			if first.k.ref == nil {
				first = e
			}
			k, ok := e.k.ref.(*Str)
			if !ok || !identifier(k.s) {
				record = false
			}
			if !record {
				break
			}
			in = append(in, k.s+": "+describe(e.v, depth+1))
		}
		if record {
			return "{" + strings.Join(in, ", ") + "}"
		}
		if first.k.ref == nil {
			return of(typeName(v), 0)
		}
		return of(typeName(v), o.live, first.k, first.v)
	}
	return typeName(v)
}

// shorten bounds a description: a few nested records would fill a prompt.
func shorten(s string) string {
	const size = 300
	if len(s) <= size {
		return s
	}
	return strings.ToValidUTF8(s[:size], "") + "..."
}

func identifier(s string) bool {
	for i, r := range s {
		if r != '_' && !unicode.IsLetter(r) && (i == 0 || !unicode.IsDigit(r)) {
			return false
		}
	}
	return s != "" && len(s) <= 40
}

func varHead(b []byte) (names, types []string, lost map[string]string, rest []byte, err error) {
	if len(b) == 0 {
		return nil, nil, nil, nil, nil
	}
	r := &varReader{b: b}
	if v, _ := r.byte(); v != varsVersion {
		return nil, nil, nil, nil, ErrVars
	}
	n, err := r.count()
	if err != nil {
		return nil, nil, nil, nil, err
	}
	for range n {
		s, err := r.text()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		d, err := r.text()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		names, types = append(names, s), append(types, d)
	}
	if n, err = r.count(); err != nil {
		return nil, nil, nil, nil, err
	}
	lost = map[string]string{}
	for range n {
		s, err := r.text()
		if err != nil {
			return nil, nil, nil, nil, err
		}
		if lost[s], err = r.text(); err != nil {
			return nil, nil, nil, nil, err
		}
	}
	return names, types, lost, r.b, nil
}

// loadVars restores saved variables. The data is checked like any input:
// damaged data gives ErrVars, and the memory limit applies.
func (vm *VM) loadVars(b []byte) (vars map[string]Value, lost map[string]string, err error) {
	names, _, lost, rest, err := varHead(b)
	if err != nil {
		return nil, nil, err
	}
	r := &varReader{vm: vm, b: rest}
	vars = make(map[string]Value, len(names))
	all := vm.list(nil) // keeps the values visible to the memory limit
	defer vm.pin(all)()
	for _, n := range names {
		v, err := r.value()
		var pe *PyError
		if errors.As(err, &pe) { // such as an unhashable key
			err = ErrVars
		}
		if err != nil {
			return nil, nil, err
		}
		if v.ref == nil {
			lost[n] = "module"
			continue
		}
		if err := vm.push(all.ref.(*List), v); err != nil {
			return nil, nil, err
		}
		vars[n] = v
	}
	if len(r.b) > 0 {
		return nil, nil, ErrVars
	}
	return vars, lost, nil
}

func (r *varReader) zone() (*Zone, error) {
	c, err := r.byte()
	if err != nil {
		return nil, err
	}
	switch c {
	case 'N':
		return nil, nil
	case 'U':
		return utcZone, nil
	case 'L':
		n, err := r.text()
		if err != nil {
			return nil, err
		}
		if z := r.zones[n]; z != nil {
			return z, nil
		}
		loc, err := time.LoadLocation(n)
		if err != nil || n == "Local" || len(r.zones) >= maxZones {
			return nil, ErrVars
		}
		if r.zones == nil {
			r.zones = map[string]*Zone{}
		}
		z := &Zone{loc: loc, name: n}
		r.zones[n] = z
		return z, nil
	case 'O':
		off, err := r.int()
		if err != nil || off <= -86400 || off >= 86400 {
			return nil, ErrVars
		}
		n, err := r.text()
		return &Zone{off: int(off), name: n}, err
	}
	return nil, ErrVars
}

// value returns an unbound value for imports that no longer exist.
func (r *varReader) value() (Value, error) {
	if r.depth > maxVarDepth+5 {
		return None, ErrVars
	}
	r.depth++
	defer func() { r.depth-- }()
	vm := r.vm
	if err := vm.tick(); err != nil {
		return None, err
	}
	tag, err := r.byte()
	if err != nil {
		return None, err
	}
	// item reads a value that must exist.
	item := func() (Value, error) {
		v, err := r.value()
		if err == nil && v.ref == nil {
			err = ErrVars
		}
		return v, err
	}
	// start numbers a container that may contain itself.
	start := func(v Value) Value {
		r.objs = append(r.objs, v)
		return v
	}
	switch tag {
	case 'N':
		return None, nil
	case 'T':
		return Bool(true), nil
	case 'F':
		return Bool(false), nil
	case 'i':
		n, err := r.int()
		return Int(n), err
	case 'f':
		if len(r.b) < 8 {
			return None, ErrVars
		}
		f := math.Float64frombits(binary.LittleEndian.Uint64(r.b))
		r.b = r.b[8:]
		return Float(f), nil
	case 'I':
		sign, err := r.byte()
		if err != nil {
			return None, err
		}
		s, err := r.str()
		if err != nil {
			return None, err
		}
		i := new(big.Int).SetBytes([]byte(s))
		if sign == 0 {
			i.Neg(i)
		}
		return vm.bigInt(i), nil
	case 's':
		s, err := r.text()
		if err != nil {
			return None, err
		}
		if err := vm.reserve(int64(len(s))); err != nil {
			return None, err
		}
		v := vm.str(s)
		if len(s) > 1 {
			start(v)
		}
		return v, nil
	case 'r':
		n, err := r.uint()
		if err != nil || n >= uint64(len(r.objs)) || r.objs[n].ref == nil {
			return None, ErrVars
		}
		return r.objs[n], nil
	case 'e':
		n, err := r.int()
		if err != nil {
			return None, err
		}
		return vm.delta(n)
	case 'a':
		n, err := r.int()
		if err != nil {
			return None, err
		}
		return vm.date(time.Unix(n, 0).UTC())
	case 't':
		n, err := r.int()
		if err != nil {
			return None, err
		}
		z, err := r.zone()
		if err != nil {
			return None, err
		}
		return vm.dateTime(time.UnixMicro(n).UTC(), z)
	case 'c':
		n, err := r.int()
		if err != nil || n < 0 || n >= usDay {
			return None, ErrVars
		}
		z, err := r.zone()
		vm.charge(48)
		return obj(&Clock{us: n, tz: z}), err
	case 'z':
		z, err := r.zone()
		if z == nil && err == nil {
			err = ErrVars
		}
		return obj(z), err
	case 'D':
		s, err := r.text()
		if err != nil {
			return None, err
		}
		d, err := vm.newDecimal(vm.str(s), newDecContext())
		if err != nil {
			return None, err
		}
		return vm.decimal(d), nil
	case 'R':
		var n [3]int64
		for i := range n {
			if n[i], err = r.int(); err != nil {
				return None, err
			}
		}
		return clsRange.new(vm, clsRange, []Value{Int(n[0]), Int(n[1]), Int(n[2])}, KW{})
	case 'M':
		n, err := r.text()
		if err != nil {
			return None, err
		}
		if vm.opt.Modules[n] == nil && !HasModule(n) {
			return Value{}, nil
		}
		m, err := vm.importModule(n)
		if err != nil {
			return None, err
		}
		return obj(m), nil
	case 'B':
		n, err := r.text()
		if err != nil {
			return None, err
		}
		return builtins[n], nil
	case 'A':
		mod, err := r.text()
		if err != nil {
			return None, err
		}
		n, err := r.text()
		if err != nil {
			return None, err
		}
		if vm.opt.Modules[mod] == nil && !HasModule(mod) {
			return Value{}, nil
		}
		m, err := vm.importModule(mod)
		if err != nil {
			return None, err
		}
		v, _ := m.get(n)
		return v, nil
	case 'p':
		id := len(r.objs)
		start(Value{})
		c, err := item()
		if err != nil {
			return None, err
		}
		cls, ok := c.ref.(*Class)
		if !ok || !cls.user || cls.module == "__main__" || cls.exc || cls.enum != nil {
			return None, ErrVars
		}
		v := vm.newInstance(cls)
		defer vm.pin(v)()
		r.objs[id] = v
		n, err := r.count()
		if err != nil || n > 100 {
			return None, ErrVars
		}
		for range n {
			name, err := r.text()
			if err != nil {
				return None, err
			}
			x, err := item()
			if err != nil {
				return None, err
			}
			vm.setSlot(v.ref.(*Instance), name, x)
		}
		return v, nil
	case 'y', 'Y':
		s, err := r.str()
		if err != nil {
			return None, err
		}
		v := vm.bytes([]byte(s))
		v.ref.(*Bytes).mut = tag == 'Y'
		return start(v), nil
	case 'l', 'u':
		n, err := r.count()
		if err != nil {
			return None, err
		}
		if err := vm.reserve(int64(24 * n)); err != nil {
			return None, err
		}
		l := vm.list(make([]Value, 0, n))
		id := len(r.objs)
		if start(l); tag == 'u' {
			r.objs[id] = Value{}
		}
		defer vm.pin(l)()
		for range n {
			v, err := item()
			if err != nil {
				return None, err
			}
			l.ref.(*List).items = append(l.ref.(*List).items, v)
		}
		if tag == 'u' {
			r.objs[id] = vm.tuple(l.ref.(*List).items)
			return r.objs[id], nil
		}
		return l, nil
	case 'S', 'Z':
		n, err := r.count()
		if err != nil {
			return None, err
		}
		s := vm.set()
		id := len(r.objs)
		if start(obj(s)); tag == 'Z' {
			r.objs[id] = Value{}
			s.frozen = true
		}
		defer vm.pin(obj(s))()
		for range n {
			v, err := item()
			if err != nil {
				return None, err
			}
			if err := s.d.set(vm, v, None); err != nil {
				return None, err
			}
		}
		r.objs[id] = obj(s)
		return obj(s), nil
	case 'q':
		m, err := r.int()
		if err != nil || m < -1 || m > math.MaxInt32 {
			return None, ErrVars
		}
		n, err := r.count()
		if err != nil {
			return None, err
		}
		vm.charge(80)
		d := &Deque{maxlen: int(m)}
		defer vm.pin(start(obj(d)))()
		for range n {
			v, err := item()
			if err != nil {
				return None, err
			}
			if err := d.pushRight(vm, v); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	case 'd', 'C', 'o', 'v':
		d := vm.dict()
		defer vm.pin(start(obj(d)))()
		switch tag {
		case 'C':
			d.cls = clsCounter
		case 'o':
			d.cls = clsOrderedDict
		case 'v':
			d.cls = clsDefaultDict
			if d.factory, err = item(); err != nil {
				return None, err
			}
			if !d.factory.isNone() && !vm.callable(d.factory) {
				return None, ErrVars
			}
		}
		n, err := r.count()
		if err != nil {
			return None, err
		}
		for range n {
			k, err := item()
			if err != nil {
				return None, err
			}
			v, err := item()
			if err != nil {
				return None, err
			}
			if err := d.set(vm, k, v); err != nil {
				return None, err
			}
		}
		return obj(d), nil
	}
	return None, ErrVars
}
