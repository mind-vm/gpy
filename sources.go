package gpy

import (
	"crypto/sha256"
	"fmt"
	"io/fs"
	"slices"
	"sync"
)

// sources remembers compiled scripts. An application runs many of them more
// than once: a workflow that waited, for example, starts again from the top.
type sources struct {
	mu    sync.Mutex
	known map[[32]byte]*source
	order [][32]byte
	size  int
}

type source struct {
	prog     *Program
	warnings []Diagnostic
	size     int
}

// maxSources is the size of all remembered programs together. It must stay
// small compared to the memory of a worker.
const maxSources = 4 << 20

// compile checks and compiles a script, or finds it. Everything the result
// depends on is in the key, except for the modules: they are always the same
// for one sources. A script with variables of an earlier one is not
// remembered, as their types are part of the check.
func (s *sources) compile(m *runMsg, modules fs.FS, host *Host, inputs []string) (*Program, []Diagnostic, error) {
	slices.Sort(inputs)
	sigs := host.signatures()
	slices.Sort(sigs)
	key := sha256.Sum256(fmt.Appendf(nil, "%q %q %t %t %q %q", m.name, m.src, m.check, m.count, inputs, sigs))
	keep := len(m.vars) == 0
	if keep {
		s.mu.Lock()
		x := s.known[key]
		s.mu.Unlock()
		if x != nil {
			return x.prog, slices.Clone(x.warnings), nil
		}
	}
	x := &source{}
	var err error
	if m.check {
		if x.warnings, err = checkFirst(m.name, m.src, CheckOptions{Modules: modules, Host: host, Inputs: inputs, Vars: m.vars}); err != nil {
			return nil, nil, err
		}
	}
	if x.prog, err = Compile(m.name, m.src, CompileOptions{Modules: modules, Host: host, Count: m.count}); err != nil {
		return nil, nil, err
	}
	if !keep {
		return x.prog, x.warnings, nil
	}
	x.size = len(x.prog.Marshal())
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.known[key] == nil && x.size <= maxSources/4 {
		if s.known == nil {
			s.known = map[[32]byte]*source{}
		}
		s.known[key] = x
		s.order = append(s.order, key)
		for s.size += x.size; s.size > maxSources; s.order = s.order[1:] {
			s.size -= s.known[s.order[0]].size
			delete(s.known, s.order[0])
		}
	}
	return x.prog, slices.Clone(x.warnings), nil
}

// signatures lists the host functions as the workers get them.
func (h *Host) signatures() []string {
	var out []string
	if h != nil {
		for _, f := range h.funcs {
			out = append(out, " "+f.sig)
		}
		for mod, fs := range h.modules {
			for _, f := range fs {
				out = append(out, mod+" "+f.sig)
			}
		}
	}
	return out
}
