package vm

import (
	"fmt"
	"strings"
)

func excClass(name string, base *Class) *Class {
	c := &Class{hdr: hdr{static}, name: name, module: "builtins", qual: name, exc: true, attrs: map[string]Value{}, doc: None}
	if base == nil {
		c.bases = []*Class{clsObject}
		c.mro = []*Class{c, clsObject}
	} else {
		c.bases = []*Class{base}
		c.mro = append([]*Class{c}, base.mro...)
	}
	excClasses = append(excClasses, c)
	return c
}

var excClasses []*Class

func init() {
	for _, c := range excClasses {
		c.new = excNew
	}
}

var (
	excBase           = excClass("BaseException", nil)
	excException      = excClass("Exception", excBase)
	excGeneratorExit  = excClass("GeneratorExit", excBase)
	excSystemExit     = excClass("SystemExit", excBase)
	excKeyboard       = excClass("KeyboardInterrupt", excBase)
	excArithmetic     = excClass("ArithmeticError", excException)
	excOverflow       = excClass("OverflowError", excArithmetic)
	excZeroDivision   = excClass("ZeroDivisionError", excArithmetic)
	excFloatingPoint  = excClass("FloatingPointError", excArithmetic)
	excAssertionError = excClass("AssertionError", excException)
	excAttributeError = excClass("AttributeError", excException)
	excBuffer         = excClass("BufferError", excException)
	excEOF            = excClass("EOFError", excException)
	excImportError    = excClass("ImportError", excException)
	excModuleNotFound = excClass("ModuleNotFoundError", excImportError)
	excLookupError    = excClass("LookupError", excException)
	excIndexError     = excClass("IndexError", excLookupError)
	excKeyError       = excClass("KeyError", excLookupError)
	excMemoryError    = excClass("MemoryError", excException)
	excNameError      = excClass("NameError", excException)
	excUnboundLocal   = excClass("UnboundLocalError", excNameError)
	excOSError        = excClass("OSError", excException)
	excTimeout        = excClass("TimeoutError", excOSError)
	excPermission     = excClass("PermissionError", excOSError)
	excConnection     = excClass("ConnectionError", excOSError)
	excFileNotFound   = excClass("FileNotFoundError", excOSError)
	excFileExists     = excClass("FileExistsError", excOSError)
	excReference      = excClass("ReferenceError", excException)
	excRuntimeError   = excClass("RuntimeError", excException)
	excNotImplemented = excClass("NotImplementedError", excRuntimeError)
	excRecursionError = excClass("RecursionError", excRuntimeError)
	excStopIteration  = excClass("StopIteration", excException)
	excSyntaxError    = excClass("SyntaxError", excException)
	excSystemError    = excClass("SystemError", excException)
	excTypeError      = excClass("TypeError", excException)
	excValueError     = excClass("ValueError", excException)
	excUnicode        = excClass("UnicodeError", excValueError)
	excUnicodeDecode  = excClass("UnicodeDecodeError", excUnicode)
	excUnicodeEncode  = excClass("UnicodeEncodeError", excUnicode)
	excWarning        = excClass("Warning", excException)
	excUserWarning    = excClass("UserWarning", excWarning)
	excDeprecation    = excClass("DeprecationWarning", excWarning)
	excRuntimeWarning = excClass("RuntimeWarning", excWarning)
	excIndentation    = excClass("IndentationError", excSyntaxError)
)

// Known by name only, for except clauses and own raises.
func init() {
	for base, names := range map[*Class][]string{
		excOSError:     {"BlockingIOError", "ChildProcessError", "InterruptedError", "IsADirectoryError", "NotADirectoryError", "ProcessLookupError"},
		excConnection:  {"BrokenPipeError", "ConnectionAbortedError", "ConnectionRefusedError", "ConnectionResetError"},
		excWarning:     {"BytesWarning", "EncodingWarning", "FutureWarning", "ImportWarning", "PendingDeprecationWarning", "ResourceWarning", "SyntaxWarning", "UnicodeWarning"},
		excIndentation: {"TabError"},
		excUnicode:     {"UnicodeTranslateError"},
	} {
		for _, n := range names {
			c := excClass(n, base)
			c.new = excNew
			builtins[n] = obj(c)
		}
	}
}

func excNew(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
	if len(kw.names) > 0 && !(cls.isSub(excImportError) || cls.isSub(excAttributeError) || cls.isSub(excNameError)) {
		return None, vm.raise(excTypeError, "%s() takes no keyword arguments", cls.name)
	}
	v := vm.newInstance(cls)
	o := v.ref.(*Instance)
	o.exc = &excData{args: vm.tuple(append([]Value(nil), a...))}
	for i, n := range kw.names {
		vm.setSlot(o, n, kw.vals[i])
	}
	return v, nil
}

// excInit is BaseException.__init__.
var excInit = &Native{hdr: hdr{static}, name: "__init__", kind: nkMethod, fn: func(vm *VM, a []Value, kw KW) (Value, error) {
	o, ok := a[0].ref.(*Instance)
	if !ok || o.exc == nil {
		return None, vm.raise(excTypeError, "descriptor '__init__' requires a 'BaseException' object")
	}
	if len(kw.names) > 0 {
		return None, vm.raise(excTypeError, "%s() takes no keyword arguments", o.cls.name)
	}
	o.exc.args = vm.tuple(append([]Value(nil), a[1:]...))
	return None, nil
}}

func (vm *VM) raise(cls *Class, f string, a ...any) error {
	msg := f
	if len(a) > 0 {
		msg = fmt.Sprintf(f, a...)
	}
	return vm.raiseArgs(cls, vm.str(msg))
}

func (vm *VM) raiseArgs(cls *Class, a ...Value) error {
	v := vm.newInstance(cls)
	o := v.ref.(*Instance)
	o.exc = &excData{args: vm.tuple(a)}
	return &PyError{o}
}

func (vm *VM) unbound(n string) error {
	return vm.raise(excUnboundLocal, "cannot access local variable '%s' where it is not associated with a value", n)
}

func (vm *VM) globalMissing(m *Module, i int) (Value, error) {
	if v := builtins[m.index_(i)]; v.ref != nil {
		return v, nil
	}
	return Value{}, vm.nameError(m, i)
}

func (m *Module) index_(i int) string {
	for n, j := range m.index {
		if j == i {
			return n
		}
	}
	return "?"
}

func (vm *VM) nameError(m *Module, i int) error {
	return vm.raise(excNameError, "name '%s' is not defined", m.index_(i))
}

func (vm *VM) toExc(v Value) (*Instance, error) {
	switch o := v.ref.(type) {
	case *Instance:
		if o.exc != nil {
			return o, nil
		}
	case *Class:
		if o.exc {
			r, err := vm.callArgs(v)
			if err != nil {
				return nil, err
			}
			if e, ok := r.ref.(*Instance); ok && e.exc != nil {
				return e, nil
			}
		}
	}
	return nil, vm.raise(excTypeError, "exceptions must derive from BaseException")
}

// setContext records ctx as the exception handled while e was raised.
func setContext(e, ctx *Instance) {
	if e == ctx || e.exc.context.ref != nil {
		return
	}
	n := 0
	for x := ctx; x != nil && n < 100; n++ { // avoid cycles
		next, _ := x.exc.context.ref.(*Instance)
		if next == e {
			x.exc.context = Value{}
			break
		}
		x = next
	}
	e.exc.context = obj(ctx)
}

func (vm *VM) doRaise(a []Value) error {
	if len(a) == 0 {
		return vm.raise(excRuntimeError, "No active exception to reraise")
	}
	e, err := vm.toExc(a[0])
	if err != nil {
		return err
	}
	if len(a) == 2 {
		if a[1].isNone() {
			e.exc.cause = None
		} else {
			c, err := vm.toExc(a[1])
			if err != nil {
				return vm.raise(excTypeError, "exception causes must derive from BaseException")
			}
			e.exc.cause = obj(c)
		}
	}
	return &PyError{e}
}

func (vm *VM) matchExc(e *Instance, t Value) (bool, error) {
	switch o := t.ref.(type) {
	case *Class:
		if o.exc {
			return e.cls.isSub(o), nil
		}
	case *Tuple:
		hit := false
		for _, x := range o.items {
			c, ok := x.ref.(*Class)
			if !ok || !c.exc {
				return false, vm.raise(excTypeError, "catching classes that do not inherit from BaseException is not allowed")
			}
			hit = hit || e.cls.isSub(c)
		}
		return hit, nil
	}
	return false, vm.raise(excTypeError, "catching classes that do not inherit from BaseException is not allowed")
}

// excString is str(exception).
func (vm *VM) excString(o *Instance) (string, error) {
	if err := vm.enter(); err != nil {
		return "", err
	}
	defer vm.leave()
	args := o.exc.args.ref.(*Tuple).items
	switch len(args) {
	case 0:
		return "", nil
	case 1:
		if o.cls.isSub(excKeyError) {
			return vm.repr(args[0])
		}
		return vm.toStr(args[0])
	}
	if o.cls.isSub(excOSError) && len(args) == 2 {
		a, err := vm.toStr(args[0])
		if err != nil {
			return "", err
		}
		b, err := vm.toStr(args[1])
		return "[Errno " + a + "] " + b, err
	}
	return vm.repr(o.exc.args)
}

// excLine renders "Type: message" without running script code.
func excLine(o *Instance) string {
	msg := ""
	if len(o.exc.args.ref.(*Tuple).items) > 0 {
		quiet := New(Options{Limits: Limits{Steps: 100000, Memory: 1 << 20}})
		defer quiet.Close()
		quiet.noCall = true
		s, err := quiet.excString(o)
		if err == nil {
			msg = s
		}
	}
	if msg == "" {
		return o.cls.name
	}
	return o.cls.name + ": " + msg
}

// Describe returns type name, message and traceback (outermost call first)
// of a Python exception.
func (vm *VM) Describe(e *PyError) (typ, msg string, tb []TraceEntry) {
	typ = e.exc.cls.name
	vm.stop.Store(false)
	vm.alarm.Store(false)
	vm.lim.Steps, vm.lim.ExecTime = 0, 0
	vm.steps, vm.budget, vm.grant = 0, 0, 0
	vm.lim.Steps = 1_000_000
	func() {
		defer func() { recover() }()
		msg, _ = vm.toStr(obj(e.exc))
	}()
	t := e.exc.exc.tb
	for i := len(t) - 1; i >= 0; i-- {
		tb = append(tb, t[i])
	}
	return
}

func quoteList(s []string) string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = "'" + x + "'"
	}
	return strings.Join(out, ", ")
}
