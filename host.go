package gpy

import (
	"context"
	"fmt"
	"math/big"
	"reflect"
	"strings"

	"github.com/mind-vm/gpy/internal/syntax"
	"github.com/mind-vm/gpy/internal/vm"
)

// Host is a set of functions an application offers to scripts. Host
// functions run in the application with its full rights: check arguments and
// take the tenant from the context, never from the script.
//
// Register everything before using the Host; it is then safe for concurrent
// use.
type Host struct {
	funcs   map[string]*hostFunc
	modules map[string]map[string]*hostFunc
}

type hostFunc struct {
	name string
	sig  string
	def  *syntax.FunctionDef
	call vm.HostFunc
}

// NewHost returns an empty set of host functions.
func NewHost() *Host {
	return &Host{funcs: map[string]*hostFunc{}, modules: map[string]map[string]*hostFunc{}}
}

// Raise returns an error that a script sees as the given built-in exception,
// for example Raise("ValueError", "unknown task").
func Raise(typ, format string, a ...any) error {
	return &vm.RaiseError{Type: typ, Msg: fmt.Sprintf(format, a...)}
}

// Func registers fn under a Python signature:
//
//	h.Func("def create_task(title: str, done: bool = False) -> int", app.CreateTask)
//
// The signature is used to check calls before the run, to bind keyword
// arguments and defaults, and to check argument types. fn is a Go function
// taking an optional context.Context followed by one argument per parameter.
// It returns nothing, a value, an error, or a value and an error. Go structs
// are converted to and from dicts using their json tags.
//
// An error returned by fn is raised in the script as a RuntimeError with the
// error text; use Raise for other types. Do not return errors with internal
// details.
func (h *Host) Func(signature string, fn any) error {
	f, err := newHostFunc(signature, fn)
	if err == nil {
		h.funcs[f.name] = f
	}
	return err
}

// ModuleFunc registers fn as a member of an importable module.
func (h *Host) ModuleFunc(module, signature string, fn any) error {
	f, err := newHostFunc(signature, fn)
	if err != nil {
		return err
	}
	if module == "" || vm.HasModule(module) || strings.Contains(module, ".") {
		return fmt.Errorf("gpy: invalid host module name %q", module)
	}
	if h.modules[module] == nil {
		h.modules[module] = map[string]*hostFunc{}
	}
	h.modules[module][f.name] = f
	return nil
}

// Signatures lists the Python signatures, for example for a prompt.
func (h *Host) Signatures() []string {
	var out []string
	for _, n := range sortedKeys(h.funcs) {
		out = append(out, h.funcs[n].sig)
	}
	for _, m := range sortedKeys(h.modules) {
		for _, n := range sortedKeys(h.modules[m]) {
			out = append(out, "# import "+m+"\n"+h.modules[m][n].sig)
		}
	}
	return out
}

func (h *Host) bind(o *vm.Options, record func(*vm.HostCall)) {
	for n, f := range h.funcs {
		o.Globals[n] = vm.Host(n, f.call, record)
	}
	if len(h.modules) > 0 {
		o.Modules = map[string]func(*vm.VM) (*vm.Module, error){}
	}
	for m, fs := range h.modules {
		o.Modules[m] = func(*vm.VM) (*vm.Module, error) {
			vals := map[string]vm.Value{}
			for n, f := range fs {
				vals[n] = vm.Host(m+"."+n, f.call, record)
			}
			return vm.NewModule(m, vals), nil
		}
	}
}

var (
	ctxType = reflect.TypeFor[context.Context]()
	errType = reflect.TypeFor[error]()
)

// parseSignature parses a Python function signature.
func parseSignature(signature string) (*hostFunc, error) {
	sig := strings.TrimSpace(signature)
	src := strings.TrimSpace(strings.TrimSuffix(sig, "..."))
	src = strings.TrimSuffix(src, ":") + ": pass\n"
	m, err := syntax.Parse("signature", src)
	if err != nil {
		return nil, fmt.Errorf("gpy: invalid signature %q: %w", signature, err)
	}
	var def *syntax.FunctionDef
	if len(m.Body) == 1 {
		def, _ = m.Body[0].(*syntax.FunctionDef)
	}
	if def == nil {
		return nil, fmt.Errorf("gpy: invalid signature %q: expected a def", signature)
	}
	if def.Args.Vararg != nil || def.Args.Kwarg != nil {
		return nil, fmt.Errorf("gpy: %s: *args and **kwargs are not supported in host functions", def.Name)
	}
	return &hostFunc{name: def.Name, def: def, sig: strings.TrimSuffix(src, " pass\n") + " ..."}, nil
}

type sitesKey struct{}

// CallSites tells a host function from where it was called: the call itself
// first, then the calls of the functions around it. ctx is the context the
// host function was given.
func CallSites(ctx context.Context) []Site {
	s, _ := ctx.Value(sitesKey{}).([]Site)
	return s
}

func newHostFunc(signature string, fn any) (*hostFunc, error) {
	f, err := parseSignature(signature)
	if err != nil {
		return nil, err
	}
	def := f.def
	params := append(append([]syntax.Arg{}, def.Args.Params...), def.Args.KwOnly...)
	defaults := make([]any, len(params))
	for i, p := range params {
		if p.Default != nil {
			c, ok := p.Default.(*syntax.Const)
			if !ok {
				return nil, fmt.Errorf("gpy: %s: default of %s must be a constant", def.Name, p.Name)
			}
			defaults[i] = c.Val
		}
	}
	v := reflect.ValueOf(fn)
	if v.Kind() != reflect.Func || v.IsNil() {
		return nil, fmt.Errorf("gpy: %s: not a function: %T", def.Name, fn)
	}
	t := v.Type()
	first := 0
	if t.NumIn() > 0 && t.In(0) == ctxType {
		first = 1
	}
	if t.IsVariadic() || t.NumIn()-first != len(params) {
		return nil, fmt.Errorf("gpy: %s: Go function has %d parameters, signature has %d", def.Name, t.NumIn()-first, len(params))
	}
	hasErr := t.NumOut() > 0 && t.Out(t.NumOut()-1) == errType
	if n := t.NumOut(); n > 2 || n == 2 && !hasErr {
		return nil, fmt.Errorf("gpy: %s: Go function must return (T, error), T, error or nothing", def.Name)
	}
	f.call = func(ctx context.Context, c *vm.HostCall) (any, error) {
		vals, err := bindHost(def, params, defaults, c)
		if err != nil {
			return nil, err
		}
		in := make([]reflect.Value, 0, t.NumIn())
		if first == 1 {
			in = append(in, reflect.ValueOf(context.WithValue(ctx, sitesKey{}, c.Sites)))
		}
		for i, x := range vals {
			dst := reflect.New(t.In(first + i)).Elem()
			if err := assign(dst, x); err != nil {
				return nil, Raise("TypeError", "%s() argument '%s': %v", def.Name, params[i].Name, err)
			}
			in = append(in, dst)
		}
		out := v.Call(in)
		if hasErr {
			if e := out[len(out)-1]; !e.IsNil() {
				return nil, e.Interface().(error)
			}
			out = out[:len(out)-1]
		}
		if len(out) == 0 {
			return nil, nil
		}
		return out[0].Interface(), nil
	}
	return f, nil
}

func bindHost(def *syntax.FunctionDef, params []syntax.Arg, defaults []any, c *vm.HostCall) ([]any, error) {
	npos := len(def.Args.Params)
	if len(c.Args) > npos {
		return nil, Raise("TypeError", "%s() takes %d positional arguments but %d were given", def.Name, npos, len(c.Args))
	}
	vals := make([]any, len(params))
	set := make([]bool, len(params))
	for i, a := range c.Args {
		vals[i], set[i] = a, true
	}
	used := 0
	for i, p := range params {
		if a, ok := c.Kwargs[p.Name]; ok {
			if set[i] {
				return nil, Raise("TypeError", "%s() got multiple values for argument '%s'", def.Name, p.Name)
			}
			vals[i], set[i] = a, true
			used++
		}
	}
	if used < len(c.Kwargs) {
	next:
		for _, n := range sortedKeys(c.Kwargs) {
			for _, p := range params {
				if p.Name == n {
					continue next
				}
			}
			return nil, Raise("TypeError", "%s() got an unexpected keyword argument '%s'", def.Name, n)
		}
	}
	for i, p := range params {
		if !set[i] {
			if p.Default == nil {
				return nil, Raise("TypeError", "%s() missing required argument: '%s'", def.Name, p.Name)
			}
			vals[i] = defaults[i]
			continue
		}
		if p.Ann != nil && !accepts(p.Ann, vals[i]) {
			return nil, Raise("TypeError", "%s() argument '%s' must be %s, not %s", def.Name, p.Name, syntax.Format(p.Ann), pyType(vals[i]))
		}
	}
	return vals, nil
}

func pyType(v any) string {
	switch v.(type) {
	case nil:
		return "None"
	case bool:
		return "bool"
	case int64, *big.Int:
		return "int"
	case float64:
		return "float"
	case string:
		return "str"
	case []byte:
		return "bytes"
	case []any:
		return "list"
	case map[string]any:
		return "dict"
	}
	return fmt.Sprintf("%T", v)
}

// accepts checks a value against an annotation. Unknown annotations accept
// everything.
func accepts(ann syntax.Expr, v any) bool {
	switch a := ann.(type) {
	case *syntax.Const:
		if a.Val == nil {
			return v == nil
		}
	case *syntax.BinOp:
		if a.Op == syntax.BitOr {
			return accepts(a.L, v) || accepts(a.R, v)
		}
	case *syntax.Name:
		t := pyType(v)
		switch a.ID {
		case "int", "str", "bool", "bytes", "list", "dict":
			return t == a.ID || a.ID == "int" && t == "bool"
		case "float":
			return t == "float" || t == "int" || t == "bool"
		case "None":
			return v == nil
		}
	case *syntax.Subscript:
		n, _ := a.X.(*syntax.Name)
		if n == nil {
			return true
		}
		switch n.ID {
		case "Optional":
			return v == nil || accepts(a.Idx, v)
		case "list", "List", "Sequence", "Iterable":
			l, ok := v.([]any)
			if !ok {
				return false
			}
			for _, x := range l {
				if !accepts(a.Idx, x) {
					return false
				}
			}
			return true
		case "dict", "Dict", "Mapping":
			m, ok := v.(map[string]any)
			if t, is := a.Idx.(*syntax.Tuple); ok && is && len(t.Elts) == 2 {
				for _, x := range m {
					if !accepts(t.Elts[1], x) {
						return false
					}
				}
			}
			return ok
		case "Literal":
			opts := []syntax.Expr{a.Idx}
			if t, ok := a.Idx.(*syntax.Tuple); ok {
				opts = t.Elts
			}
			for _, o := range opts {
				if c, ok := o.(*syntax.Const); ok && c.Val == v {
					return true
				}
			}
			return false
		}
	}
	return true
}

// assign stores plain data from a script in a Go variable.
func assign(dst reflect.Value, v any) error {
	t := dst.Type()
	if v == nil {
		switch t.Kind() {
		case reflect.Pointer, reflect.Interface, reflect.Slice, reflect.Map:
			return nil
		}
		return fmt.Errorf("must not be None")
	}
	r := reflect.ValueOf(v)
	if r.Type().AssignableTo(t) {
		dst.Set(r)
		return nil
	}
	bad := func() error { return fmt.Errorf("cannot use %s here", pyType(v)) }
	switch t.Kind() {
	case reflect.Pointer:
		p := reflect.New(t.Elem())
		if err := assign(p.Elem(), v); err != nil {
			return err
		}
		dst.Set(p)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		i, ok := v.(int64)
		if !ok {
			return bad()
		}
		if dst.OverflowInt(i) {
			return fmt.Errorf("integer %d is out of range", i)
		}
		dst.SetInt(i)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		i, ok := v.(int64)
		if !ok {
			return bad()
		}
		if i < 0 || dst.OverflowUint(uint64(i)) {
			return fmt.Errorf("integer %d is out of range", i)
		}
		dst.SetUint(uint64(i))
	case reflect.Float32, reflect.Float64:
		switch x := v.(type) {
		case float64:
			dst.SetFloat(x)
		case int64:
			dst.SetFloat(float64(x))
		default:
			return bad()
		}
	case reflect.String:
		s, ok := v.(string)
		if !ok {
			return bad()
		}
		dst.SetString(s)
	case reflect.Bool:
		b, ok := v.(bool)
		if !ok {
			return bad()
		}
		dst.SetBool(b)
	case reflect.Slice:
		l, ok := v.([]any)
		if !ok {
			return bad()
		}
		s := reflect.MakeSlice(t, len(l), len(l))
		for i, x := range l {
			if err := assign(s.Index(i), x); err != nil {
				return fmt.Errorf("item %d: %w", i, err)
			}
		}
		dst.Set(s)
	case reflect.Map:
		m, ok := v.(map[string]any)
		if !ok || t.Key().Kind() != reflect.String {
			return bad()
		}
		out := reflect.MakeMapWithSize(t, len(m))
		for k, x := range m {
			e := reflect.New(t.Elem()).Elem()
			if err := assign(e, x); err != nil {
				return fmt.Errorf("key %q: %w", k, err)
			}
			out.SetMapIndex(reflect.ValueOf(k).Convert(t.Key()), e)
		}
		dst.Set(out)
	case reflect.Struct:
		m, ok := v.(map[string]any)
		if !ok {
			return bad()
		}
		for i := range t.NumField() {
			f := t.Field(i)
			if !f.IsExported() {
				continue
			}
			n, _, _ := strings.Cut(f.Tag.Get("json"), ",")
			if n == "-" {
				continue
			}
			if n == "" {
				n = f.Name
			}
			if x, ok := m[n]; ok {
				if err := assign(dst.Field(i), x); err != nil {
					return fmt.Errorf("field %q: %w", n, err)
				}
			}
		}
	default:
		return bad()
	}
	return nil
}
