package vm

// Deque is collections.deque, a ring buffer.
type Deque struct {
	hdr
	buf    []Value
	head   int
	n      int
	maxlen int // -1: unbounded
}

func (*Deque) class() *Class { return clsDeque }
func (d *Deque) length() int { return d.n }
func (d *Deque) at(i int) *Value {
	i += d.head
	if i >= len(d.buf) {
		i -= len(d.buf)
	}
	return &d.buf[i]
}
func (d *Deque) trace(t *tracer) { t.size += int64(24 * len(d.buf)); t.values(d.buf) }
func (d *Deque) values() []Value {
	out := make([]Value, d.n)
	for i := range out {
		out[i] = *d.at(i)
	}
	return out
}
func (d *Deque) grow(vm *VM) error {
	if d.n < len(d.buf) {
		return nil
	}
	n := len(d.buf)*2 + 8
	if err := vm.reserve(int64(24 * n)); err != nil {
		return err
	}
	vm.charge(int64(24 * n))
	b := make([]Value, n)
	copy(b, d.values())
	d.buf, d.head = b, 0
	return nil
}
func (d *Deque) pushRight(vm *VM, v Value) error {
	if d.maxlen == 0 {
		return nil
	}
	if d.maxlen > 0 && d.n >= d.maxlen {
		d.popLeft()
	}
	if err := d.grow(vm); err != nil {
		return err
	}
	d.n++
	*d.at(d.n - 1) = v
	return nil
}
func (d *Deque) pushLeft(vm *VM, v Value) error {
	if d.maxlen == 0 {
		return nil
	}
	if d.maxlen > 0 && d.n >= d.maxlen {
		d.popRight()
	}
	if err := d.grow(vm); err != nil {
		return err
	}
	d.head--
	if d.head < 0 {
		d.head += len(d.buf)
	}
	d.n++
	d.buf[d.head] = v
	return nil
}
func (d *Deque) popLeft() Value {
	p := d.at(0)
	v := *p
	*p = Value{}
	d.head++
	if d.head == len(d.buf) {
		d.head = 0
	}
	d.n--
	return v
}
func (d *Deque) popRight() Value {
	p := d.at(d.n - 1)
	v := *p
	*p = Value{}
	d.n--
	return v
}
func (d *Deque) iterate(vm *VM) Value {
	i, n := 0, d.n
	return vm.funcIter(clsIterator, []Value{obj(d)}, func(vm *VM) (Value, bool, error) {
		if d.n != n {
			return Value{}, false, vm.raise(excRuntimeError, "deque mutated during iteration")
		}
		if i >= d.n {
			return Value{}, false, nil
		}
		i++
		return *d.at(i - 1), true, nil
	})
}
func (d *Deque) getItem(vm *VM, k Value) (Value, error) {
	i, err := vm.seqIndex(k, d.n, "deque")
	if err != nil {
		return None, err
	}
	return *d.at(i), nil
}
func (d *Deque) setItem(vm *VM, k, v Value) error {
	i, err := vm.seqIndex(k, d.n, "deque")
	if err != nil {
		return err
	}
	if v.ref != nil {
		*d.at(i) = v
		return nil
	}
	vals := d.values()
	vals = append(vals[:i], vals[i+1:]...)
	vm.work(d.n / 8)
	d.head, d.n = 0, len(vals)
	clear(d.buf)
	copy(d.buf, vals)
	return nil
}
func (d *Deque) rotate(k int) {
	if d.n == 0 {
		return
	}
	k %= d.n
	if k < 0 {
		k += d.n
	}
	v := d.values()
	for i, x := range v {
		*d.at((i + k) % d.n) = x
	}
}
