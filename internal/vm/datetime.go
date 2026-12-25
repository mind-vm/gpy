package vm

import (
	"fmt"
	"math"
	"math/big"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata" // time zones must not depend on the host

	"github.com/mind-vm/gpy/internal/syntax"
)

type (
	// timedelta in microseconds
	Delta struct {
		hdr
		us int64
	}
	// Date holds midnight UTC.
	Date struct {
		hdr
		t time.Time
	}
	// DateTime holds the wall clock time as UTC, plus an optional zone.
	DateTime struct {
		hdr
		t  time.Time
		tz *Zone
	}
	Clock struct {
		hdr
		us int64 // microseconds since midnight
		tz *Zone
	}
	Zone struct {
		hdr
		off  int // seconds
		name string
		loc  *time.Location // for named zones
	}
)

var (
	clsDelta    = newBuiltinClass("timedelta", "datetime", clsObject)
	clsDate     = newBuiltinClass("date", "datetime", clsObject)
	clsDateTime = newBuiltinClass("datetime", "datetime", clsDate)
	clsClock    = newBuiltinClass("time", "datetime", clsObject)
	clsTZInfo   = newBuiltinClass("tzinfo", "datetime", clsObject)
	clsTimezone = newBuiltinClass("timezone", "datetime", clsTZInfo)
	clsZoneInfo = newBuiltinClass("ZoneInfo", "zoneinfo", clsTZInfo)
	utcZone     = &Zone{hdr: hdr{static}, name: "UTC"}
	excZone     = func() *Class {
		c := excClass("ZoneInfoNotFoundError", excKeyError)
		c.module = "zoneinfo"
		return c
	}()
)

func (*Delta) class() *Class    { return clsDelta }
func (*Date) class() *Class     { return clsDate }
func (*DateTime) class() *Class { return clsDateTime }
func (*Clock) class() *Class    { return clsClock }
func (z *Zone) class() *Class {
	if z.loc != nil {
		return clsZoneInfo
	}
	return clsTimezone
}

const (
	usSec = int64(1_000_000)
	usDay = 86400 * usSec
	maxUs = 100_000_000 * usDay // timedelta range of this implementation
)

func (vm *VM) delta(us int64) (Value, error) {
	if us > maxUs || us < -maxUs {
		return None, vm.raise(excOverflow, "days=%d; must have magnitude <= %d", us/usDay, maxUs/usDay)
	}
	vm.charge(32)
	return obj(&Delta{us: us}), nil
}

func (vm *VM) dateOK(t time.Time) error {
	if y := t.Year(); y < 1 || y > 9999 {
		return vm.raise(excOverflow, "date value out of range")
	}
	return nil
}

func (vm *VM) date(t time.Time) (Value, error) {
	vm.charge(48)
	t = time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC)
	return obj(&Date{t: t}), vm.dateOK(t)
}

func (vm *VM) dateTime(t time.Time, tz *Zone) (Value, error) {
	vm.charge(64)
	return obj(&DateTime{t: t.Truncate(time.Microsecond), tz: tz}), vm.dateOK(t)
}

func (vm *VM) fromTime(t time.Time) (Value, error) {
	name, off := t.Zone()
	z := &Zone{off: off, name: name}
	if off == 0 {
		z = utcZone
	} else if l := t.Location().String(); l != "Local" && l != "" {
		if loc, err := time.LoadLocation(l); err == nil {
			z = &Zone{loc: loc, name: l}
		}
	}
	return vm.dateTime(time.Date(t.Year(), t.Month(), t.Day(), t.Hour(), t.Minute(), t.Second(), t.Nanosecond(), time.UTC), z)
}

// offsetAt returns the UTC offset for a wall clock time.
func (z *Zone) offsetAt(wall time.Time) (int, string) {
	if z.loc == nil {
		return z.off, z.label()
	}
	t := time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), wall.Nanosecond(), z.loc)
	n, off := t.Zone()
	return off, n
}

func (z *Zone) label() string {
	if z.name != "" {
		return z.name
	}
	return "UTC" + map[bool]string{true: "", false: offsetStr(z.off, ":")}[z.off == 0]
}

func (d *DateTime) utc() time.Time {
	if d.tz == nil {
		return d.t
	}
	off, _ := d.tz.offsetAt(d.t)
	return d.t.Add(-time.Duration(off) * time.Second)
}

func (d *DateTime) in(z *Zone) time.Time {
	u := d.utc()
	off := z.off
	if z.loc != nil {
		_, off = u.In(z.loc).Zone()
	}
	return u.Add(time.Duration(off) * time.Second)
}

func offsetStr(off int, sep string) string {
	s := "+"
	if off < 0 {
		s, off = "-", -off
	}
	r := fmt.Sprintf("%s%02d%s%02d", s, off/3600, sep, off/60%60)
	if off%60 != 0 {
		r += fmt.Sprintf("%s%02d", sep, off%60)
	}
	return r
}

func (d *Delta) str(vm *VM) (string, error) {
	days, rem := floorDiv(d.us, usDay)
	s := ""
	if days != 0 {
		p := "s"
		if days == 1 || days == -1 {
			p = ""
		}
		s = fmt.Sprintf("%d day%s, ", days, p)
	}
	sec := rem / usSec
	s += fmt.Sprintf("%d:%02d:%02d", sec/3600, sec/60%60, sec%60)
	if u := rem % usSec; u != 0 {
		s += fmt.Sprintf(".%06d", u)
	}
	return s, nil
}

func floorDiv(a, b int64) (int64, int64) {
	q, r := a/b, a%b
	if r != 0 && (r < 0) != (b < 0) {
		q--
		r += b
	}
	return q, r
}

func (d *Delta) repr(vm *VM) (string, error) {
	days, rem := floorDiv(d.us, usDay)
	var p []string
	if days != 0 {
		p = append(p, fmt.Sprintf("days=%d", days))
	}
	if s := rem / usSec; s != 0 {
		p = append(p, fmt.Sprintf("seconds=%d", s))
	}
	if u := rem % usSec; u != 0 {
		p = append(p, fmt.Sprintf("microseconds=%d", u))
	}
	if len(p) == 0 {
		return "datetime.timedelta(0)", nil
	}
	return "datetime.timedelta(" + strings.Join(p, ", ") + ")", nil
}
func (d *Delta) isTrue() bool     { return d.us != 0 }
func (d *Delta) hashOf() uint64   { return hashInt(d.us) }
func (d *Delta) toGo() any        { return time.Duration(d.us) * time.Microsecond }
func (d *Delta) abs(vm *VM) Value { return obj(&Delta{us: max(d.us, -d.us)}) }
func (d *Delta) attr(vm *VM, n string) (Value, bool, error) {
	days, rem := floorDiv(d.us, usDay)
	switch n {
	case "days":
		return Int(days), true, nil
	case "seconds":
		return Int(rem / usSec), true, nil
	case "microseconds":
		return Int(rem % usSec), true, nil
	}
	return Value{}, false, nil
}
func (d *Delta) negate(vm *VM, op syntax.Op) (Value, bool) {
	switch op {
	case syntax.Neg:
		return obj(&Delta{us: -d.us}), true
	case syntax.UPos:
		return obj(d), true
	}
	return None, false
}
func (d *Delta) compareTo(vm *VM, b Value) (int, bool) {
	if o, ok := b.ref.(*Delta); ok {
		return numCmp(Int(d.us), Int(o.us)), true
	}
	return 2, false
}

func (vm *VM) scale(d *Delta, f float64) (Value, error) {
	r := math.RoundToEven(float64(d.us) * f)
	if math.IsNaN(r) || math.Abs(r) > float64(maxUs) {
		return None, vm.raise(excOverflow, "timedelta value out of range")
	}
	return vm.delta(int64(r))
}

func (d *Delta) binary(vm *VM, op syntax.Op, o Value, rev bool) (Value, error) {
	switch x := o.ref.(type) {
	case *Delta:
		switch op {
		case syntax.Add:
			return vm.delta(d.us + x.us)
		case syntax.Sub:
			if rev {
				return vm.delta(x.us - d.us)
			}
			return vm.delta(d.us - x.us)
		case syntax.Div, syntax.FloorDiv, syntax.Mod:
			a, b := d.us, x.us
			if rev {
				a, b = b, a
			}
			if b == 0 {
				return None, vm.raise(excZeroDivision, "division by zero")
			}
			q, r := floorDiv(a, b)
			switch op {
			case syntax.Div:
				return Float(float64(a) / float64(b)), nil
			case syntax.FloorDiv:
				return Int(q), nil
			}
			return vm.delta(r)
		}
	case *intTag, *boolTag, *floatTag:
		f, _, _ := vm.toFloat(o)
		switch op {
		case syntax.Mul:
			if i, ok := o.asInt(); ok {
				if v, ok := mulOK(d.us, i); ok {
					return vm.delta(v)
				}
			}
			return vm.scale(d, f)
		case syntax.Div, syntax.FloorDiv:
			if rev {
				break
			}
			if f == 0 {
				return None, vm.raise(excZeroDivision, "division by zero")
			}
			if i, ok := o.asInt(); ok {
				if op == syntax.FloorDiv {
					q, _ := floorDiv(d.us, i)
					return vm.delta(q)
				}
				r, _ := new(big.Rat).SetFrac64(d.us, i).Float64()
				return vm.delta(int64(math.RoundToEven(r)))
			}
			if op == syntax.Div {
				return vm.scale(d, 1/f)
			}
		}
	}
	return NotImpl, nil
}

func isoDate(t time.Time) string { return fmt.Sprintf("%04d-%02d-%02d", t.Year(), t.Month(), t.Day()) }

func isoClock(us int64, spec string) (string, bool) {
	s := us / usSec
	h, m, sec, u := s/3600, s/60%60, s%60, us%usSec
	switch spec {
	case "auto":
		if u != 0 {
			return fmt.Sprintf("%02d:%02d:%02d.%06d", h, m, sec, u), true
		}
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sec), true
	case "hours":
		return fmt.Sprintf("%02d", h), true
	case "minutes":
		return fmt.Sprintf("%02d:%02d", h, m), true
	case "seconds":
		return fmt.Sprintf("%02d:%02d:%02d", h, m, sec), true
	case "milliseconds":
		return fmt.Sprintf("%02d:%02d:%02d.%03d", h, m, sec, u/1000), true
	case "microseconds":
		return fmt.Sprintf("%02d:%02d:%02d.%06d", h, m, sec, u), true
	}
	return "", false
}

func clockUs(t time.Time) int64 {
	return int64(t.Hour())*3600*usSec + int64(t.Minute())*60*usSec + int64(t.Second())*usSec + int64(t.Nanosecond()/1000)
}

func (d *Date) str(vm *VM) (string, error) { return isoDate(d.t), nil }
func (d *Date) repr(vm *VM) (string, error) {
	return fmt.Sprintf("datetime.date(%d, %d, %d)", d.t.Year(), d.t.Month(), d.t.Day()), nil
}
func (d *Date) hashOf() uint64 { return hashInt(d.t.Unix()) }
func (d *Date) toGo() any      { return d.t }
func (d *Date) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "year":
		return Int(int64(d.t.Year())), true, nil
	case "month":
		return Int(int64(d.t.Month())), true, nil
	case "day":
		return Int(int64(d.t.Day())), true, nil
	}
	return Value{}, false, nil
}
func (d *Date) compareTo(vm *VM, b Value) (int, bool) {
	if o, ok := b.ref.(*Date); ok {
		return d.t.Compare(o.t), true
	}
	return 2, false
}
func (d *Date) format(vm *VM, spec string) (string, error) { return vm.strftime(spec, d.t, nil, d.t) }
func (d *Date) binary(vm *VM, op syntax.Op, o Value, rev bool) (Value, error) {
	switch x := o.ref.(type) {
	case *Delta:
		days, _ := floorDiv(x.us, usDay)
		if op == syntax.Add {
			return vm.date(d.t.AddDate(0, 0, int(days)))
		}
		if op == syntax.Sub && !rev {
			return vm.date(d.t.AddDate(0, 0, int(-days)))
		}
	case *Date:
		if op == syntax.Sub {
			a, b := d.t, x.t
			if rev {
				a, b = b, a
			}
			return vm.delta((a.Unix() - b.Unix()) * usSec)
		}
	}
	return NotImpl, nil
}

func (d *DateTime) iso(sep, spec string) (string, bool) {
	c, ok := isoClock(clockUs(d.t), spec)
	s := isoDate(d.t) + sep + c
	if d.tz != nil {
		off, _ := d.tz.offsetAt(d.t)
		s += offsetStr(off, ":")
	}
	return s, ok
}
func (d *DateTime) str(vm *VM) (string, error) { s, _ := d.iso(" ", "auto"); return s, nil }
func (d *DateTime) repr(vm *VM) (string, error) {
	s := fmt.Sprintf("datetime.datetime(%d, %d, %d, %d, %d", d.t.Year(), d.t.Month(), d.t.Day(), d.t.Hour(), d.t.Minute())
	if us := d.t.Nanosecond() / 1000; d.t.Second() != 0 || us != 0 {
		s += fmt.Sprintf(", %d", d.t.Second())
		if us != 0 {
			s += fmt.Sprintf(", %d", us)
		}
	}
	if d.tz != nil {
		z, _ := d.tz.repr(vm)
		s += ", tzinfo=" + z
	}
	return s + ")", nil
}
func (d *DateTime) hashOf() uint64 { return hashInt(d.utc().UnixMicro()) }
func (d *DateTime) toGo() any {
	if d.tz == nil {
		return d.t
	}
	loc := d.tz.loc
	if loc == nil {
		loc = time.FixedZone(d.tz.label(), d.tz.off)
		if d.tz == utcZone {
			loc = time.UTC
		}
	}
	return d.utc().In(loc)
}
func (d *DateTime) attr(vm *VM, n string) (Value, bool, error) {
	switch n {
	case "year":
		return Int(int64(d.t.Year())), true, nil
	case "month":
		return Int(int64(d.t.Month())), true, nil
	case "day":
		return Int(int64(d.t.Day())), true, nil
	case "hour":
		return Int(int64(d.t.Hour())), true, nil
	case "minute":
		return Int(int64(d.t.Minute())), true, nil
	case "second":
		return Int(int64(d.t.Second())), true, nil
	case "microsecond":
		return Int(int64(d.t.Nanosecond() / 1000)), true, nil
	case "tzinfo":
		return zoneValue(d.tz), true, nil
	case "fold":
		return Int(0), true, nil
	}
	return Value{}, false, nil
}

func zoneValue(z *Zone) Value {
	if z == nil {
		return None
	}
	return obj(z)
}
func (d *DateTime) compareTo(vm *VM, b Value) (int, bool) {
	o, ok := b.ref.(*DateTime)
	if !ok {
		return 2, false
	}
	if (d.tz == nil) != (o.tz == nil) {
		return 2, true
	}
	return d.utc().Compare(o.utc()), true
}
func (d *DateTime) format(vm *VM, spec string) (string, error) {
	return vm.strftime(spec, d.t, d.tz, d.t)
}
func (d *DateTime) binary(vm *VM, op syntax.Op, o Value, rev bool) (Value, error) {
	switch x := o.ref.(type) {
	case *Delta:
		us := x.us
		if op == syntax.Sub && !rev {
			us = -us
		} else if op != syntax.Add {
			return NotImpl, nil
		}
		days, rem := floorDiv(us, usDay)
		return vm.dateTime(d.t.AddDate(0, 0, int(days)).Add(time.Duration(rem)*time.Microsecond), d.tz)
	case *DateTime:
		if op == syntax.Sub {
			if (d.tz == nil) != (x.tz == nil) {
				return None, vm.raise(excTypeError, "can't subtract offset-naive and offset-aware datetimes")
			}
			a, b := d, x
			if rev {
				a, b = b, a
			}
			if a.tz == b.tz {
				return vm.delta(a.t.UnixMicro() - b.t.UnixMicro())
			}
			return vm.delta(a.utc().UnixMicro() - b.utc().UnixMicro())
		}
	}
	return NotImpl, nil
}

func (c *Clock) wall() time.Time {
	return time.Date(1900, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(c.us) * time.Microsecond)
}
func (c *Clock) iso(spec string) (string, bool) {
	s, ok := isoClock(c.us, spec)
	if c.tz != nil && c.tz.loc == nil {
		s += offsetStr(c.tz.off, ":")
	}
	return s, ok
}
func (c *Clock) str(vm *VM) (string, error) { s, _ := c.iso("auto"); return s, nil }
func (c *Clock) repr(vm *VM) (string, error) {
	t := c.wall()
	s := fmt.Sprintf("datetime.time(%d, %d", t.Hour(), t.Minute())
	if us := t.Nanosecond() / 1000; t.Second() != 0 || us != 0 {
		s += fmt.Sprintf(", %d", t.Second())
		if us != 0 {
			s += fmt.Sprintf(", %d", us)
		}
	}
	if c.tz != nil {
		z, _ := c.tz.repr(vm)
		s += ", tzinfo=" + z
	}
	return s + ")", nil
}
func (c *Clock) hashOf() uint64 { return hashInt(c.us) }
func (c *Clock) toGo() any      { s, _ := c.iso("auto"); return s }
func (c *Clock) attr(vm *VM, n string) (Value, bool, error) {
	d := &DateTime{t: c.wall(), tz: c.tz}
	switch n {
	case "hour", "minute", "second", "microsecond", "tzinfo", "fold":
		return d.attr(vm, n)
	}
	return Value{}, false, nil
}
func (c *Clock) compareTo(vm *VM, b Value) (int, bool) {
	o, ok := b.ref.(*Clock)
	if !ok {
		return 2, false
	}
	if (c.tz == nil) != (o.tz == nil) {
		return 2, true
	}
	x, y := c.us, o.us
	if c.tz != nil {
		x, y = x-int64(c.tz.off)*usSec, y-int64(o.tz.off)*usSec
	}
	return numCmp(Int(x), Int(y)), true
}
func (c *Clock) format(vm *VM, spec string) (string, error) {
	return vm.strftime(spec, c.wall(), c.tz, c.wall())
}

func (z *Zone) str(vm *VM) (string, error) { return z.label(), nil }
func (z *Zone) repr(vm *VM) (string, error) {
	if z == utcZone {
		return "datetime.timezone.utc", nil
	}
	if z.loc != nil {
		return "zoneinfo.ZoneInfo(key=" + quoteStr(z.name) + ")", nil
	}
	d, _ := (&Delta{us: int64(z.off) * usSec}).repr(vm)
	if z.name != "" {
		d += ", " + quoteStr(z.name)
	}
	return "datetime.timezone(" + d + ")", nil
}
func (z *Zone) hashOf() uint64 { return hashInt(int64(z.off)) + hashString(z.zoneKey()) }
func (z *Zone) zoneKey() string {
	if z.loc != nil {
		return z.name
	}
	return ""
}
func (z *Zone) compareTo(vm *VM, b Value) (int, bool) {
	o, ok := b.ref.(*Zone)
	if ok && z.off == o.off && z.zoneKey() == o.zoneKey() {
		return 0, true
	}
	return 2, ok
}
func (z *Zone) attr(vm *VM, n string) (Value, bool, error) {
	if n == "key" && z.loc != nil {
		return vm.str(z.name), true, nil
	}
	return Value{}, false, nil
}

var (
	dayNames   = []string{"Monday", "Tuesday", "Wednesday", "Thursday", "Friday", "Saturday", "Sunday"}
	monthNames = []string{"January", "February", "March", "April", "May", "June", "July", "August", "September", "October", "November", "December"}
)

func pyWeekday(t time.Time) int { return (int(t.Weekday()) + 6) % 7 }

func (vm *VM) strftime(f string, t time.Time, tz *Zone, wall time.Time) (string, error) {
	var b strings.Builder
	h12 := (t.Hour()+11)%12 + 1
	ampm := "AM"
	if t.Hour() >= 12 {
		ampm = "PM"
	}
	for i := 0; i < len(f); i++ {
		if f[i] != '%' || i+1 >= len(f) {
			b.WriteByte(f[i])
			continue
		}
		if err := vm.grown(&b); err != nil {
			return "", err
		}
		i++
		pad := true
		if f[i] == '-' && i+1 < len(f) {
			pad = false
			i++
		}
		num := func(v, w int) {
			if pad {
				fmt.Fprintf(&b, "%0*d", w, v)
			} else {
				b.WriteString(strconv.Itoa(v))
			}
		}
		yd := t.YearDay()
		wd := pyWeekday(t)
		switch f[i] {
		case 'a':
			b.WriteString(dayNames[wd][:3])
		case 'A':
			b.WriteString(dayNames[wd])
		case 'w':
			b.WriteString(strconv.Itoa(int(t.Weekday())))
		case 'u':
			b.WriteString(strconv.Itoa(wd + 1))
		case 'd':
			num(t.Day(), 2)
		case 'e':
			fmt.Fprintf(&b, "%2d", t.Day())
		case 'b', 'h':
			b.WriteString(monthNames[t.Month()-1][:3])
		case 'B':
			b.WriteString(monthNames[t.Month()-1])
		case 'm':
			num(int(t.Month()), 2)
		case 'y':
			num(t.Year()%100, 2)
		case 'Y':
			fmt.Fprintf(&b, "%04d", t.Year())
		case 'C':
			num(t.Year()/100, 2)
		case 'H':
			num(t.Hour(), 2)
		case 'I':
			num(h12, 2)
		case 'p':
			b.WriteString(ampm)
		case 'M':
			num(t.Minute(), 2)
		case 'S':
			num(t.Second(), 2)
		case 'f':
			fmt.Fprintf(&b, "%06d", t.Nanosecond()/1000)
		case 'j':
			num(yd, 3)
		case 'U':
			num((yd+6-int(t.Weekday()))/7, 2)
		case 'W':
			num((yd+6-wd)/7, 2)
		case 'V':
			_, w := t.ISOWeek()
			num(w, 2)
		case 'G':
			y, _ := t.ISOWeek()
			fmt.Fprintf(&b, "%04d", y)
		case 'z':
			if tz != nil {
				off, _ := tz.offsetAt(wall)
				b.WriteString(offsetStr(off, ""))
			}
		case ':':
			if i+1 < len(f) && f[i+1] == 'z' {
				i++
				if tz != nil {
					off, _ := tz.offsetAt(wall)
					b.WriteString(offsetStr(off, ":"))
				}
			} else {
				b.WriteString("%:")
			}
		case 'Z':
			if tz != nil {
				_, n := tz.offsetAt(wall)
				b.WriteString(n)
			}
		case 's':
			b.WriteString(strconv.FormatInt((&DateTime{t: t, tz: tz}).utc().Unix(), 10))
		case 'c', 'x', 'X', 'D', 'F', 'T', 'R', 'r':
			s, err := vm.strftime(map[byte]string{'c': "%a %b %e %H:%M:%S %Y", 'x': "%m/%d/%y", 'X': "%H:%M:%S", 'D': "%m/%d/%y",
				'F': "%Y-%m-%d", 'T': "%H:%M:%S", 'R': "%H:%M", 'r': "%I:%M:%S %p"}[f[i]], t, tz, wall)
			if err != nil {
				return "", err
			}
			b.WriteString(s)
		case 'n':
			b.WriteByte('\n')
		case 't':
			b.WriteByte('\t')
		case '%':
			b.WriteByte('%')
		default:
			b.WriteByte('%')
			b.WriteByte(f[i])
		}
	}
	if err := vm.reserve(int64(b.Len())); err != nil {
		return "", err
	}
	return b.String(), nil
}

func (vm *VM) strptime(s, f string) (time.Time, *Zone, error) {
	orig, of := s, f
	bad := func() (time.Time, *Zone, error) {
		return time.Time{}, nil, vm.raise(excValueError, "time data %s does not match format %s", quoteStr(orig), quoteStr(of))
	}
	y, mo, d, h, mi, sec, us, yday := 1900, 1, 1, 0, 0, 0, 0, 0
	pm, h12 := -1, false
	var tz *Zone
	num := func(w int) (int, bool) {
		i := 0
		for i < len(s) && i < w && isDigit(s[i]) {
			i++
		}
		if i == 0 {
			return 0, false
		}
		n, _ := strconv.Atoi(s[:i])
		s = s[i:]
		return n, true
	}
	word := func(names []string, short bool) (int, bool) {
		for i, n := range names {
			if short {
				n = n[:3]
			}
			if len(s) >= len(n) && strings.EqualFold(s[:len(n)], n) {
				s = s[len(n):]
				return i, true
			}
		}
		return 0, false
	}
	f = strings.NewReplacer("%T", "%H:%M:%S", "%F", "%Y-%m-%d", "%D", "%m/%d/%y", "%R", "%H:%M", "%c", "%a %b %d %H:%M:%S %Y", "%x", "%m/%d/%y", "%X", "%H:%M:%S").Replace(f)
	for i := 0; i < len(f); i++ {
		if isSpace(rune(f[i])) {
			s = strings.TrimLeftFunc(s, isSpace)
			continue
		}
		if f[i] != '%' {
			if s == "" || s[0] != f[i] {
				return bad()
			}
			s = s[1:]
			continue
		}
		i++
		if i >= len(f) {
			return time.Time{}, nil, vm.raise(excValueError, "stray %% in format %s", quoteStr(of))
		}
		ok := true
		switch f[i] {
		case 'Y':
			if len(s) < 4 {
				return bad()
			}
			y, ok = num(4)
		case 'y':
			if y, ok = num(2); y < 69 {
				y += 2000
			} else {
				y += 1900
			}
		case 'm':
			if mo, ok = num(2); mo < 1 || mo > 12 {
				return bad()
			}
		case 'd', 'e':
			s = strings.TrimLeft(s, " ")
			if d, ok = num(2); d < 1 || d > 31 {
				return bad()
			}
		case 'H':
			if h, ok = num(2); h > 23 {
				return bad()
			}
		case 'I':
			h12 = true
			if h, ok = num(2); h < 1 || h > 12 {
				return bad()
			}
		case 'M':
			if mi, ok = num(2); mi > 59 {
				return bad()
			}
		case 'S':
			if sec, ok = num(2); sec > 61 {
				return bad()
			}
		case 'f':
			n := len(s)
			us, ok = num(6)
			for k := n - len(s); k < 6; k++ {
				us *= 10
			}
		case 'j':
			if yday, ok = num(3); yday < 1 || yday > 366 {
				return bad()
			}
		case 'a':
			_, ok = word(dayNames, true)
		case 'A':
			_, ok = word(dayNames, false)
		case 'w', 'u':
			_, ok = num(1)
		case 'b', 'h':
			mo, ok = word(monthNames, true)
			mo++
		case 'B':
			mo, ok = word(monthNames, false)
			mo++
		case 'p':
			if len(s) < 2 {
				return bad()
			}
			switch strings.ToUpper(s[:2]) {
			case "AM":
				pm = 0
			case "PM":
				pm = 1
			default:
				return bad()
			}
			s = s[2:]
		case 'z':
			z, rest, zok := parseOffset(s)
			if !zok {
				return bad()
			}
			tz, s = z, rest
		case 'Z':
			n := 0
			for n < len(s) && (s[n]|32 >= 'a' && s[n]|32 <= 'z') {
				n++
			}
			if z := strings.ToUpper(s[:n]); z == "UTC" || z == "GMT" {
				// accepted, but like CPython the result stays naive
			} else {
				return bad()
			}
			s = s[n:]
		case '%':
			if s == "" || s[0] != '%' {
				return bad()
			}
			s = s[1:]
		default:
			return time.Time{}, nil, vm.raise(excValueError, "'%c' is a bad directive in format %s", f[i], quoteStr(of))
		}
		if !ok {
			return bad()
		}
	}
	if s != "" {
		return time.Time{}, nil, vm.raise(excValueError, "unconverted data remains: %s", s)
	}
	if h12 {
		h %= 12
		if pm == 1 {
			h += 12
		}
	}
	t := time.Date(y, time.Month(mo), d, h, mi, min(sec, 59), us*1000, time.UTC)
	if yday > 0 {
		t = time.Date(y, 1, 1, h, mi, sec, us*1000, time.UTC).AddDate(0, 0, yday-1)
	} else if t.Day() != d {
		return time.Time{}, nil, vm.raise(excValueError, "day %d must be in range 1..%d for month %d in year %d", d, daysIn(y, mo), mo, y)
	}
	return t, tz, nil
}

func daysIn(y, m int) int { return time.Date(y, time.Month(m)+1, 0, 0, 0, 0, 0, time.UTC).Day() }

// parseOffset reads Z, +HH, +HHMM, +HH:MM or +HH:MM:SS.
func parseOffset(s string) (*Zone, string, bool) {
	if s == "" {
		return nil, s, false
	}
	if s[0] == 'Z' {
		return utcZone, s[1:], true
	}
	if s[0] != '+' && s[0] != '-' {
		return nil, s, false
	}
	neg := s[0] == '-'
	s = s[1:]
	var v [3]int
	for i := range v {
		if i > 0 && s != "" && s[0] == ':' {
			s = s[1:]
		} else if i > 0 && (s == "" || !isDigit(s[0])) {
			break
		}
		if len(s) < 2 || !isDigit(s[0]) || !isDigit(s[1]) {
			return nil, s, false
		}
		v[i] = int(s[0]-'0')*10 + int(s[1]-'0')
		s = s[2:]
	}
	if v[0] > 23 || v[1] > 59 || v[2] > 59 {
		return nil, s, false
	}
	off := v[0]*3600 + v[1]*60 + v[2]
	if neg {
		off = -off
	}
	if off == 0 {
		return utcZone, s, true
	}
	return &Zone{off: off}, s, true
}

func parseISODate(s string) (time.Time, string, bool) {
	digits := func(i, n int) (int, bool) {
		if len(s) < i+n {
			return 0, false
		}
		v := 0
		for _, c := range []byte(s[i : i+n]) {
			if !isDigit(c) {
				return 0, false
			}
			v = v*10 + int(c-'0')
		}
		return v, true
	}
	y, ok := digits(0, 4)
	if !ok || y < 1 {
		return time.Time{}, s, false
	}
	at := 4
	dash := len(s) > 4 && s[4] == '-'
	if dash {
		at++
	}
	if len(s) > at && s[at] == 'W' {
		w, ok := digits(at+1, 2)
		at += 3
		d := 1
		if dash && len(s) > at && s[at] == '-' {
			at++
		}
		if v, k := digits(at, 1); k {
			d = v
			at++
		}
		if !ok || w < 1 || w > 53 || d < 1 || d > 7 {
			return time.Time{}, s, false
		}
		j4 := time.Date(y, 1, 4, 0, 0, 0, 0, time.UTC)
		return j4.AddDate(0, 0, (w-1)*7+d-1-pyWeekday(j4)), s[at:], true
	}
	m, ok1 := digits(at, 2)
	at += 2
	if dash {
		if len(s) <= at || s[at] != '-' {
			return time.Time{}, s, false
		}
		at++
	}
	d, ok2 := digits(at, 2)
	if !ok1 || !ok2 || m < 1 || m > 12 || d < 1 || d > daysIn(y, m) {
		return time.Time{}, s, false
	}
	return time.Date(y, time.Month(m), d, 0, 0, 0, 0, time.UTC), s[at+2:], true
}

func parseISOClock(s string) (int64, *Zone, bool) {
	var v [3]int
	i := 0
	colon := false
	for ; i < 3; i++ {
		if i > 0 {
			if s == "" || s[0] != ':' && !isDigit(s[0]) {
				break
			}
			if i == 1 {
				colon = s[0] == ':'
			}
			if colon {
				if s[0] != ':' {
					return 0, nil, false
				}
				s = s[1:]
			}
		}
		if len(s) < 2 || !isDigit(s[0]) || !isDigit(s[1]) {
			return 0, nil, false
		}
		v[i] = int(s[0]-'0')*10 + int(s[1]-'0')
		s = s[2:]
	}
	us := int64(0)
	if i == 3 && s != "" && (s[0] == '.' || s[0] == ',') {
		s = s[1:]
		n := 0
		for n < len(s) && isDigit(s[n]) {
			if n < 6 {
				us = us*10 + int64(s[n]-'0')
			}
			n++
		}
		if n == 0 {
			return 0, nil, false
		}
		for k := n; k < 6; k++ {
			us *= 10
		}
		s = s[n:]
	}
	if v[0] > 23 || v[1] > 59 || v[2] > 59 {
		return 0, nil, false
	}
	var z *Zone
	if s != "" {
		var ok bool
		if z, s, ok = parseOffset(s); !ok || s != "" {
			return 0, nil, false
		}
	}
	return int64(v[0]*3600+v[1]*60+v[2])*usSec + us, z, true
}

func (vm *VM) zoneArg(v Value) (*Zone, error) {
	if v.ref == nil || v.isNone() {
		return nil, nil
	}
	z, ok := v.ref.(*Zone)
	if !ok {
		return nil, vm.raise(excTypeError, "tzinfo argument must be None or of a tzinfo subclass, not type '%s'", typeName(v))
	}
	return z, nil
}

func (vm *VM) ranged(v Value, def, lo, hi int, name string) (int, error) {
	if v.ref == nil {
		return def, nil
	}
	if _, ok := v.ref.(*floatTag); ok {
		return 0, vm.raise(excTypeError, "'float' object cannot be interpreted as an integer")
	}
	i, err := vm.index(v, "")
	if err != nil {
		return 0, err
	}
	if i < lo || i > hi {
		return 0, vm.raise(excValueError, "%s must be in %d..%d, not %d", name, lo, hi, i)
	}
	return i, nil
}

func (vm *VM) mkDate(y, m, d Value, old time.Time) (time.Time, error) {
	yy, err := vm.ranged(y, old.Year(), 1, 9999, "year")
	if err != nil {
		return old, err
	}
	mm, err := vm.ranged(m, int(old.Month()), 1, 12, "month")
	if err != nil {
		return old, err
	}
	dd, err := vm.ranged(d, old.Day(), minInt, maxInt, "day")
	if err != nil {
		return old, err
	}
	if n := daysIn(yy, mm); dd < 1 || dd > n {
		return old, vm.raise(excValueError, "day %d must be in range 1..%d for month %d in year %d", dd, n, mm, yy)
	}
	return time.Date(yy, time.Month(mm), dd, 0, 0, 0, 0, time.UTC), nil
}

const minInt = -maxInt - 1

func (vm *VM) mkClock(p []Value, old int64) (int64, error) {
	o := [4]int{int(old / (3600 * usSec)), int(old / (60 * usSec) % 60), int(old / usSec % 60), int(old % usSec)}
	names := [4]string{"hour", "minute", "second", "microsecond"}
	hi := [4]int{23, 59, 59, 999999}
	for i := range o {
		v, err := vm.ranged(p[i], o[i], 0, hi[i], names[i])
		if err != nil {
			return 0, err
		}
		o[i] = v
	}
	return int64(o[0]*3600+o[1]*60+o[2])*usSec + int64(o[3]), nil
}

func (vm *VM) tupleTime(t time.Time) Value {
	c := vm.interned["struct_time"]
	if c.ref == nil {
		cl, err := vm.namedTuple("struct_time", "time", []string{"tm_year", "tm_mon", "tm_mday", "tm_hour", "tm_min", "tm_sec", "tm_wday", "tm_yday", "tm_isdst"}, nil)
		if err != nil {
			return None
		}
		c = obj(cl)
		vm.intern("struct_time", c)
	}
	n := func(i int) Value { return Int(int64(i)) }
	v, _ := vm.callArgs(c, n(t.Year()), n(int(t.Month())), n(t.Day()), n(t.Hour()), n(t.Minute()), n(t.Second()), n(pyWeekday(t)), n(t.YearDay()), n(0))
	return v
}

func (vm *VM) unixTime(v Value) (time.Time, error) {
	f, err := vm.floatArg(v)
	if err != nil {
		return time.Time{}, err
	}
	if math.IsNaN(f) || math.Abs(f) > 253402300800 {
		return time.Time{}, vm.raise(excValueError, "year is out of range")
	}
	return time.UnixMicro(int64(math.RoundToEven(f * 1e6))).UTC(), nil
}

func init() {
	clsDelta.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("timedelta", a, kw, &p, 0, "days", "seconds", "microseconds", "milliseconds", "minutes", "hours", "weeks"); err != nil {
			return None, err
		}
		unit := [7]int64{usDay, usSec, 1, 1000, 60 * usSec, 3600 * usSec, 7 * usDay}
		total := new(big.Rat)
		for i, u := range unit {
			if p[i].ref == nil {
				continue
			}
			r := new(big.Rat)
			if b := asBig(p[i]); b != nil {
				r.SetInt(b)
			} else if _, ok := p[i].ref.(*floatTag); ok {
				if r.SetFloat64(p[i].f()) == nil {
					return None, vm.raise(excValueError, "cannot convert float NaN to integer")
				}
			} else {
				return None, vm.raise(excTypeError, "unsupported type for timedelta %s component: %s", []string{"days", "seconds", "microseconds", "milliseconds", "minutes", "hours", "weeks"}[i], typeName(p[i]))
			}
			total.Add(total, r.Mul(r, new(big.Rat).SetInt64(u)))
		}
		// round half to even
		q, m := new(big.Int).DivMod(total.Num(), total.Denom(), new(big.Int))
		if c := m.Lsh(m, 1).Cmp(total.Denom()); c > 0 || c == 0 && q.Bit(0) == 1 {
			q.Add(q, big.NewInt(1))
		}
		if !q.IsInt64() {
			return None, vm.raise(excOverflow, "timedelta value out of range")
		}
		return vm.delta(q.Int64())
	}
	def(clsDelta, map[string]NativeFn{"total_seconds": func(vm *VM, a []Value, kw KW) (Value, error) {
		return Float(float64(a[0].ref.(*Delta).us) / 1e6), nil
	}})
	st := func(us int64) Value { return obj(&Delta{hdr: hdr{static}, us: us}) }
	setAttr(clsDelta, "min", st(-maxUs))
	setAttr(clsDelta, "max", st(maxUs))
	setAttr(clsDelta, "resolution", st(1))

	clsDate.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("date", a, kw, &p, 3, "year", "month", "day"); err != nil {
			return None, err
		}
		t, err := vm.mkDate(p[0], p[1], p[2], time.Time{})
		if err != nil {
			return None, err
		}
		return vm.date(t)
	}
	clsDateTime.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		for i, n := range kw.names {
			if n == "fold" {
				kw = KW{append(append([]string{}, kw.names[:i]...), kw.names[i+1:]...), append(append([]Value{}, kw.vals[:i]...), kw.vals[i+1:]...)}
				break
			}
		}
		if err := vm.parse("datetime", a, kw, &p, 3, "year", "month", "day", "hour", "minute", "second", "microsecond", "tzinfo"); err != nil {
			return None, err
		}
		t, err := vm.mkDate(p[0], p[1], p[2], time.Time{})
		if err != nil {
			return None, err
		}
		us, err := vm.mkClock(p[3:7], 0)
		if err != nil {
			return None, err
		}
		z, err := vm.zoneArg(p[7])
		if err != nil {
			return None, err
		}
		return vm.dateTime(t.Add(time.Duration(us)*time.Microsecond), z)
	}
	clsClock.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("time", a, kw, &p, 0, "hour", "minute", "second", "microsecond", "tzinfo", "*", "fold"); err != nil {
			return None, err
		}
		us, err := vm.mkClock(p[:4], 0)
		if err != nil {
			return None, err
		}
		z, err := vm.zoneArg(p[4])
		vm.charge(48)
		return obj(&Clock{us: us, tz: z}), err
	}
	clsTimezone.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("timezone", a, kw, &p, 1, "offset", "name"); err != nil {
			return None, err
		}
		d, ok := p[0].ref.(*Delta)
		if !ok {
			return None, vm.raise(excTypeError, "timezone() argument 1 must be datetime.timedelta, not %s", typeName(p[0]))
		}
		if d.us <= -usDay || d.us >= usDay {
			return None, vm.raise(excValueError, "offset must be a timedelta strictly between -timedelta(hours=24) and timedelta(hours=24)")
		}
		z := &Zone{off: int(d.us / usSec)}
		if p[1].ref != nil {
			n, err := vm.strArg(p[1], "timezone()")
			if err != nil {
				return None, err
			}
			z.name = n
		} else if d.us == 0 {
			return obj(utcZone), nil
		}
		vm.charge(64)
		return obj(z), nil
	}
	clsZoneInfo.new = func(vm *VM, cls *Class, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("ZoneInfo", a, kw, &p, 1, "key"); err != nil {
			return None, err
		}
		n, err := vm.strArg(p[0], "ZoneInfo()")
		if err != nil {
			return None, err
		}
		if z, ok := vm.interned["tz:"+n]; ok {
			return z, nil
		}
		loc, e := time.LoadLocation(n)
		if e != nil || n == "" || n == "Local" {
			return None, vm.raiseArgs(excZone, vm.str("No time zone found with key "+n))
		}
		vm.charge(256)
		z := obj(&Zone{loc: loc, name: n})
		vm.intern("tz:"+n, z)
		return z, nil
	}
	setAttr(clsTimezone, "utc", obj(utcZone))
	zoneAt := func(name string, f func(vm *VM, off int, label string) (Value, error)) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) {
			if len(a) != 2 {
				return None, vm.raise(excTypeError, "%s() takes exactly one argument (%d given)", name, len(a)-1)
			}
			z := a[0].ref.(*Zone)
			d, ok := a[1].ref.(*DateTime)
			if !ok {
				if z.loc != nil {
					return None, nil
				}
				return f(vm, z.off, z.label())
			}
			off, l := z.offsetAt(d.t)
			return f(vm, off, l)
		}
	}
	for _, c := range []*Class{clsTimezone, clsZoneInfo} {
		def(c, map[string]NativeFn{
			"utcoffset": zoneAt("utcoffset", func(vm *VM, off int, l string) (Value, error) { return vm.delta(int64(off) * usSec) }),
			"tzname":    zoneAt("tzname", func(vm *VM, off int, l string) (Value, error) { return vm.str(l), nil }),
			"dst":       zoneAt("dst", func(vm *VM, off int, l string) (Value, error) { return None, nil }),
		})
	}

	timeOf := func(v Value) (time.Time, *Zone) {
		switch o := v.ref.(type) {
		case *Date:
			return o.t, nil
		case *DateTime:
			return o.t, o.tz
		case *Clock:
			return o.wall(), o.tz
		}
		return time.Time{}, nil
	}
	strf := func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("strftime", a[1:], kw, &p, 1, "format"); err != nil {
			return None, err
		}
		f, err := vm.strArg(p[0], "strftime()")
		if err != nil {
			return None, err
		}
		t, z := timeOf(a[0])
		s, err := vm.strftime(f, t, z, t)
		return vm.str(s), err
	}
	get := func(f func(vm *VM, t time.Time) Value) NativeFn {
		return func(vm *VM, a []Value, kw KW) (Value, error) { t, _ := timeOf(a[0]); return f(vm, t), nil }
	}
	both := map[string]NativeFn{
		"strftime":   strf,
		"weekday":    get(func(vm *VM, t time.Time) Value { return Int(int64(pyWeekday(t))) }),
		"isoweekday": get(func(vm *VM, t time.Time) Value { return Int(int64(pyWeekday(t) + 1)) }),
		"toordinal":  get(func(vm *VM, t time.Time) Value { return Int(floorOrdinal(t)) }),
		"timetuple":  get(func(vm *VM, t time.Time) Value { return vm.tupleTime(t) }),
		"ctime": func(vm *VM, a []Value, kw KW) (Value, error) {
			t, _ := timeOf(a[0])
			s, err := vm.strftime("%c", t, nil, t)
			return vm.str(s), err
		},
		"isocalendar": func(vm *VM, a []Value, kw KW) (Value, error) {
			t, _ := timeOf(a[0])
			y, w := t.ISOWeek()
			c := vm.interned["isocal"]
			if c.ref == nil {
				cl, err := vm.namedTuple("IsoCalendarDate", "datetime", []string{"year", "week", "weekday"}, nil)
				if err != nil {
					return None, err
				}
				cl.name = "datetime.IsoCalendarDate"
				c = obj(cl)
				vm.intern("isocal", c)
			}
			return vm.callArgs(c, Int(int64(y)), Int(int64(w)), Int(int64(pyWeekday(t)+1)))
		},
	}
	def(clsDate, both)
	def(clsDateTime, both)
	def(clsDate, map[string]NativeFn{
		"isoformat": get(func(vm *VM, t time.Time) Value { return vm.str(isoDate(t)) }),
		"replace": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("replace", a[1:], kw, &p, 0, "year", "month", "day"); err != nil {
				return None, err
			}
			t, _ := timeOf(a[0])
			t, err := vm.mkDate(p[0], p[1], p[2], t)
			if err != nil {
				return None, err
			}
			return vm.date(t)
		},
	})
	def(clsDateTime, map[string]NativeFn{
		"isoformat": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("isoformat", a[1:], kw, &p, 0, "sep", "timespec"); err != nil {
				return None, err
			}
			sep, err := vm.optStr(p[0], "T", "isoformat")
			if err != nil {
				return None, err
			}
			spec, err := vm.optStr(p[1], "auto", "isoformat")
			if err != nil {
				return None, err
			}
			s, ok := a[0].ref.(*DateTime).iso(sep, spec)
			if !ok {
				return None, vm.raise(excValueError, "Unknown timespec value")
			}
			return vm.str(s), nil
		},
		"replace": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("replace", a[1:], kw, &p, 0, "year", "month", "day", "hour", "minute", "second", "microsecond", "tzinfo"); err != nil {
				return None, err
			}
			d := a[0].ref.(*DateTime)
			t, err := vm.mkDate(p[0], p[1], p[2], d.t)
			if err != nil {
				return None, err
			}
			us, err := vm.mkClock(p[3:7], clockUs(d.t))
			if err != nil {
				return None, err
			}
			z := d.tz
			if p[7].ref != nil {
				if z, err = vm.zoneArg(p[7]); err != nil {
					return None, err
				}
			}
			return vm.dateTime(t.Add(time.Duration(us)*time.Microsecond), z)
		},
		"date": func(vm *VM, a []Value, kw KW) (Value, error) { return vm.date(a[0].ref.(*DateTime).t) },
		"time": func(vm *VM, a []Value, kw KW) (Value, error) {
			vm.charge(48)
			return obj(&Clock{us: clockUs(a[0].ref.(*DateTime).t)}), nil
		},
		"timetz": func(vm *VM, a []Value, kw KW) (Value, error) {
			d := a[0].ref.(*DateTime)
			vm.charge(48)
			return obj(&Clock{us: clockUs(d.t), tz: d.tz}), nil
		},
		"timestamp": func(vm *VM, a []Value, kw KW) (Value, error) {
			return Float(float64(a[0].ref.(*DateTime).utc().UnixMicro()) / 1e6), nil
		},
		"astimezone": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("astimezone", a[1:], kw, &p, 0, "tz"); err != nil {
				return None, err
			}
			z, err := vm.zoneArg(p[0])
			if err != nil {
				return None, err
			}
			if z == nil {
				z = utcZone
			}
			return vm.dateTime(a[0].ref.(*DateTime).in(z), z)
		},
		"utcoffset": func(vm *VM, a []Value, kw KW) (Value, error) {
			d := a[0].ref.(*DateTime)
			if d.tz == nil {
				return None, nil
			}
			off, _ := d.tz.offsetAt(d.t)
			return vm.delta(int64(off) * usSec)
		},
		"tzname": func(vm *VM, a []Value, kw KW) (Value, error) {
			d := a[0].ref.(*DateTime)
			if d.tz == nil {
				return None, nil
			}
			_, n := d.tz.offsetAt(d.t)
			return vm.str(n), nil
		},
	})
	def(clsClock, map[string]NativeFn{
		"strftime": strf,
		"isoformat": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("isoformat", a[1:], kw, &p, 0, "timespec"); err != nil {
				return None, err
			}
			spec, err := vm.optStr(p[0], "auto", "isoformat")
			if err != nil {
				return None, err
			}
			s, ok := a[0].ref.(*Clock).iso(spec)
			if !ok {
				return None, vm.raise(excValueError, "Unknown timespec value")
			}
			return vm.str(s), nil
		},
		"replace": func(vm *VM, a []Value, kw KW) (Value, error) {
			var p params
			if err := vm.parse("replace", a[1:], kw, &p, 0, "hour", "minute", "second", "microsecond", "tzinfo"); err != nil {
				return None, err
			}
			c := a[0].ref.(*Clock)
			us, err := vm.mkClock(p[:4], c.us)
			if err != nil {
				return None, err
			}
			z := c.tz
			if p[4].ref != nil {
				if z, err = vm.zoneArg(p[4]); err != nil {
					return None, err
				}
			}
			return obj(&Clock{us: us, tz: z}), nil
		},
	})

	isDT := func(v Value) bool { return v.ref == Object(clsDateTime) }
	defClass(clsDate, "today", func(vm *VM, a []Value, kw KW) (Value, error) {
		t := vm.opt.Now().UTC()
		if isDT(a[0]) {
			return vm.dateTime(t, nil)
		}
		return vm.date(t)
	})
	defClass(clsDate, "fromtimestamp", func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("fromtimestamp", a[1:], kw, &p, 1, "timestamp", "tz"); err != nil {
			return None, err
		}
		t, err := vm.unixTime(p[0])
		if err != nil {
			return None, err
		}
		if !isDT(a[0]) {
			return vm.date(t)
		}
		z, err := vm.zoneArg(p[1])
		if err != nil || z == nil {
			v, e := vm.dateTime(t, nil)
			if err == nil {
				err = e
			}
			return v, err
		}
		return vm.dateTime((&DateTime{t: t, tz: utcZone}).in(z), z)
	})
	defClass(clsDate, "fromordinal", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "fromordinal() takes exactly one argument")
		}
		n, err := vm.ranged(a[1], 1, 1, 3652059, "ordinal")
		if err != nil {
			return None, err
		}
		t := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).AddDate(0, 0, n-1)
		if isDT(a[0]) {
			return vm.dateTime(t, nil)
		}
		return vm.date(t)
	})
	defClass(clsDate, "fromisoformat", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "fromisoformat() takes exactly one argument (%d given)", len(a)-1)
		}
		s, ok := a[1].ref.(*Str)
		if !ok {
			return None, vm.raise(excTypeError, "fromisoformat: argument must be str")
		}
		t, rest, ok := parseISODate(s.s)
		if !isDT(a[0]) {
			if len(s.s) == 10 && s.s[4] == '-' && s.s[7] == '-' && !ok {
				y, e1 := strconv.Atoi(s.s[:4])
				m, e2 := strconv.Atoi(s.s[5:7])
				d, e3 := strconv.Atoi(s.s[8:])
				if e1 == nil && e2 == nil && e3 == nil {
					if _, err := vm.mkDate(Int(int64(y)), Int(int64(m)), Int(int64(d)), t); err != nil {
						return None, err
					}
				}
			}
			if !ok || rest != "" {
				return None, vm.raise(excValueError, "Invalid isoformat string: %s", quoteStr(s.s))
			}
			return vm.date(t)
		}
		if ok && rest == "" {
			return vm.dateTime(t, nil)
		}
		if ok && len(rest) > 1 {
			if us, z, ok := parseISOClock(rest[1:]); ok {
				return vm.dateTime(t.Add(time.Duration(us)*time.Microsecond), z)
			}
		}
		return None, vm.raise(excValueError, "Invalid isoformat string: %s", quoteStr(s.s))
	})
	defClass(clsClock, "fromisoformat", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) == 2 {
			if s, ok := a[1].ref.(*Str); ok {
				if us, z, ok := parseISOClock(strings.TrimPrefix(s.s, "T")); ok {
					return obj(&Clock{us: us, tz: z}), nil
				}
				return None, vm.raise(excValueError, "Invalid isoformat string: %s", quoteStr(s.s))
			}
		}
		return None, vm.raise(excTypeError, "fromisoformat: argument must be str")
	})
	defClass(clsDateTime, "now", func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("now", a[1:], kw, &p, 0, "tz"); err != nil {
			return None, err
		}
		z, err := vm.zoneArg(p[0])
		if err != nil {
			return None, err
		}
		t := vm.opt.Now().UTC()
		if z == nil {
			return vm.dateTime(t, nil)
		}
		return vm.dateTime((&DateTime{t: t, tz: utcZone}).in(z), z)
	})
	defClass(clsDateTime, "utcfromtimestamp", func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) != 2 {
			return None, vm.raise(excTypeError, "utcfromtimestamp() takes exactly one argument")
		}
		t, err := vm.unixTime(a[1])
		if err != nil {
			return None, err
		}
		return vm.dateTime(t, nil)
	})
	defClass(clsDateTime, "utcnow", func(vm *VM, a []Value, kw KW) (Value, error) { return vm.dateTime(vm.opt.Now().UTC(), nil) })
	strp := func(vm *VM, a []Value) (time.Time, *Zone, error) {
		if len(a) != 2 {
			return time.Time{}, nil, vm.raise(excTypeError, "strptime() takes exactly 2 arguments (%d given)", len(a))
		}
		s, err := vm.strArg(a[0], "strptime()")
		if err != nil {
			return time.Time{}, nil, err
		}
		f, err := vm.strArg(a[1], "strptime()")
		if err != nil {
			return time.Time{}, nil, err
		}
		return vm.strptime(s, f)
	}
	defClass(clsDateTime, "strptime", func(vm *VM, a []Value, kw KW) (Value, error) {
		t, z, err := strp(vm, a[1:])
		if err != nil {
			return None, err
		}
		return vm.dateTime(t, z)
	})
	defClass(clsDateTime, "combine", func(vm *VM, a []Value, kw KW) (Value, error) {
		var p params
		if err := vm.parse("combine", a[1:], kw, &p, 2, "date", "time", "tzinfo"); err != nil {
			return None, err
		}
		c, ok := p[1].ref.(*Clock)
		if !ok || !p[0].ref.class().isSub(clsDate) {
			return None, vm.raise(excTypeError, "combine() requires a date and a time")
		}
		t, _ := timeOf(p[0])
		z := c.tz
		if p[2].ref != nil {
			var err error
			if z, err = vm.zoneArg(p[2]); err != nil {
				return None, err
			}
		}
		return vm.dateTime(time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, time.UTC).Add(time.Duration(c.us)*time.Microsecond), z)
	})
	lo, hi := time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC), time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
	end := hi.Add(24*time.Hour - time.Microsecond)
	setAttr(clsDate, "min", obj(&Date{hdr: hdr{static}, t: lo}))
	setAttr(clsDate, "max", obj(&Date{hdr: hdr{static}, t: hi}))
	setAttr(clsDateTime, "min", obj(&DateTime{hdr: hdr{static}, t: lo}))
	setAttr(clsDateTime, "max", obj(&DateTime{hdr: hdr{static}, t: end}))
	setAttr(clsClock, "min", obj(&Clock{hdr: hdr{static}}))
	setAttr(clsClock, "max", obj(&Clock{hdr: hdr{static}, us: usDay - 1}))
	shared("datetime", nil, map[string]Value{"date": obj(clsDate), "datetime": obj(clsDateTime), "time": obj(clsClock), "timedelta": obj(clsDelta),
		"timezone": obj(clsTimezone), "tzinfo": obj(clsTZInfo), "UTC": obj(utcZone), "MINYEAR": Int(1), "MAXYEAR": Int(9999)})
	shared("zoneinfo", nil, map[string]Value{"ZoneInfo": obj(clsZoneInfo), "ZoneInfoNotFoundError": obj(excZone)})

	timeFns["gmtime"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		t := vm.opt.Now().UTC()
		if len(a) > 0 && !a[0].isNone() {
			x, err := vm.unixTime(a[0])
			if err != nil {
				return None, err
			}
			t = x
		}
		return vm.tupleTime(t), nil
	}
	timeFns["localtime"] = timeFns["gmtime"]
	fromTuple := func(vm *VM, v Value) (time.Time, error) {
		p, err := vm.items(v)
		if err != nil {
			return time.Time{}, err
		}
		var n [6]int
		if len(p) < 6 {
			return time.Time{}, vm.raise(excTypeError, "function takes exactly 9 arguments")
		}
		for i := range n {
			if n[i], err = vm.ranged(p[i], 0, -10000, 10000, "field"); err != nil {
				return time.Time{}, err
			}
		}
		return time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.UTC), nil
	}
	timeFns["strftime"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		if len(a) < 1 || len(a) > 2 {
			return None, vm.raise(excTypeError, "strftime() takes 1 or 2 arguments")
		}
		f, err := vm.strArg(a[0], "strftime()")
		if err != nil {
			return None, err
		}
		t := vm.opt.Now().UTC()
		if len(a) == 2 {
			if t, err = fromTuple(vm, a[1]); err != nil {
				return None, err
			}
		}
		s, err := vm.strftime(f, t, utcZone, t)
		return vm.str(s), err
	}
	timeFns["strptime"] = func(vm *VM, a []Value, kw KW) (Value, error) {
		t, _, err := strp(vm, a)
		if err != nil {
			return None, err
		}
		return vm.tupleTime(t), nil
	}
	timeFns["mktime"] = one(func(vm *VM, v Value) (Value, error) { t, err := fromTuple(vm, v); return Float(float64(t.Unix())), err }, "mktime")
}

func floorOrdinal(t time.Time) int64 {
	return (t.Unix()-time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC).Unix())/86400 + 1
}
