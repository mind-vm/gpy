package vm

// This file sorts last, so its init runs after all builtin types are set up.
func init() {
	for _, c := range builtinTypes {
		for _, v := range c.attrs {
			p, ok := v.ref.(*Property)
			if !ok {
				continue
			}
			for _, f := range []Value{p.get, p.set} {
				if n, ok := f.ref.(*Native); ok {
					n.self = c
				}
			}
		}
	}
}
