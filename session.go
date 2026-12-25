package gpy

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"sync"
	"time"

	"github.com/mind-vm/gpy/internal/vm"
)

// ErrSessionLost is returned by sessions that were closed or that ended
// because of a limit, an internal error or inactivity. The variables are gone.
var ErrSessionLost = errors.New("gpy: session has ended")

// CheckError reports the findings that kept a script from being started.
type CheckError struct{ Diagnostics []Diagnostic }

func (e *CheckError) Error() string {
	var s []string
	for _, d := range e.Diagnostics {
		if d.Error {
			s = append(s, d.String())
		}
	}
	return strings.Join(s, "\n")
}

// SessionOptions configure a session.
type SessionOptions struct {
	Limits  Limits // per run, except for Memory, which covers the whole session
	Modules fs.FS
	Host    *Host
	Now     func() time.Time
	Seed    *uint64
	Sleep   bool

	overdue func() // see vm.Options
	grace   time.Duration
}

// Session runs several scripts one after the other in the same sandbox.
// Variables, functions and imports persist, like in a notebook. It is safe
// for concurrent use, but runs one script at a time.
type Session struct {
	mu      sync.Mutex
	opt     SessionOptions
	vm      *vm.VM
	globals []string // slots of the main module
	lost    bool
	// host functions still to be bound by the first run
	hostGlobals map[string]vm.Value
	res         *Result
	record      func(*HostCall) // notes a host call in res
	stdout      func(string)
}

// NewSession creates a session in this process.
func NewSession(opt SessionOptions) *Session {
	s := &Session{opt: opt}
	o := vm.Options{Limits: opt.Limits.internal(), Now: opt.Now, Seed: opt.Seed, Sleep: opt.Sleep, Globals: map[string]vm.Value{}, Overdue: opt.overdue, Grace: opt.grace}
	o.Stdout = func(t string) { s.stdout(t) }
	if opt.Host != nil {
		opt.Host.bind(&o, func(c *vm.HostCall) { s.record(c) })
	}
	s.vm = vm.New(o)
	s.hostGlobals = o.Globals
	return s
}

// ScriptOptions configure one run of a session.
type ScriptOptions struct {
	Inputs map[string]any
	Check  bool // check the script first and do not run it if there are errors
	Stdout func(string)
}

// Names lists the variables defined so far.
func (s *Session) Names() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lost {
		return nil
	}
	return s.vm.GlobalNames()
}

// Run executes a script in the session. After a *ScriptError the session
// stays usable; after a *LimitError or *InternalError it is lost.
func (s *Session) Run(ctx context.Context, name, src string, opt ScriptOptions) (*Result, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.res = &Result{}
	s.record = s.res.recorder(s.opt.Limits.internal().Exchange)
	if s.lost {
		return s.res, ErrSessionLost
	}
	if opt.Check {
		names := s.vm.GlobalNames()
		for n := range opt.Inputs {
			names = append(names, n)
		}
		var err error
		if s.res.Warnings, err = checkFirst(name, src, CheckOptions{Modules: s.opt.Modules, Host: s.opt.Host, Inputs: names}); err != nil {
			return s.res, err
		}
	}
	p, err := compileWith(name, src, CompileOptions{Modules: s.opt.Modules, Host: s.opt.Host}, s.globals)
	if err != nil {
		return s.res, err
	}
	s.globals = p.src.Main.Globals
	ctx, cancel := s.opt.Limits.timeout(ctx)
	defer cancel()
	var out strings.Builder
	s.stdout = opt.Stdout
	if s.stdout == nil {
		s.stdout = func(t string) { out.WriteString(t) }
	}
	v, err := func() (any, error) {
		vals := map[string]vm.Value{}
		for n, v := range s.hostGlobals { // only bound once
			vals[n] = v
		}
		s.hostGlobals = nil
		for n, x := range opt.Inputs {
			v, err := s.vm.FromGo(x)
			if err != nil {
				return nil, fmt.Errorf("input %q: %w", n, err)
			}
			vals[n] = v
		}
		v, err := s.vm.Feed(ctx, p.linked, vals)
		if err != nil {
			return nil, err
		}
		return s.vm.ResultToGo(v)
	}()
	r := s.res
	r.Value, r.Output, r.Truncated, r.Usage = v, out.String(), s.vm.Truncated(), s.vm.Usage()
	err = scriptError(s.vm, err)
	var le *LimitError
	var ie *InternalError
	if errors.As(err, &le) || errors.As(err, &ie) {
		s.lost = true
		s.vm.Close()
	}
	return r, err
}

// Close ends the session.
func (s *Session) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.lost {
		s.lost = true
		s.vm.Close()
	}
}

// checkFirst returns the warnings, or a *CheckError if the script has errors.
func checkFirst(name, src string, opt CheckOptions) ([]Diagnostic, error) {
	if _, _, err := vm.VarNames(opt.Vars); err != nil {
		return nil, err
	}
	d := Check(name, src, opt)
	for _, x := range d {
		if x.Error {
			return nil, &CheckError{d}
		}
	}
	return d, nil
}
