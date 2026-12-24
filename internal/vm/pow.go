package vm

import "math"

// pow computes x**y like the C library does. Go's math.Pow accumulates
// errors of several ulps (8 ** (1/3) is not 2), so this is a port of the
// FreeBSD e_pow.c algorithm.
//
// Copyright (C) 2004 by Sun Microsystems, Inc. All rights reserved.
// Permission to use, copy, modify, and distribute this software is freely
// granted, provided that this notice is preserved.
func pow(x, y float64) float64 {
	if y == 0 || x == 1 {
		return 1
	}
	if math.IsNaN(x) || math.IsNaN(y) || math.IsInf(x, 0) || math.IsInf(y, 0) || x == 0 {
		return math.Pow(x, y)
	}
	switch y {
	case 1:
		return x
	case -1:
		return 1 / x
	case 2:
		return x * x
	case 0.5:
		return math.Sqrt(x)
	}
	hi := func(f float64) int32 { return int32(math.Float64bits(f) >> 32) }
	setLow0 := func(f float64) float64 { return math.Float64frombits(math.Float64bits(f) &^ 0xffffffff) }
	setHi := func(f float64, h int32) float64 {
		return math.Float64frombits(math.Float64bits(f)&0xffffffff | uint64(uint32(h))<<32)
	}
	const (
		two53  = 9007199254740992.0
		huge   = 1e300
		tiny   = 1e-300
		l1     = 5.99999999999994648725e-01
		l2     = 4.28571428578550184252e-01
		l3     = 3.33333329818377432918e-01
		l4     = 2.72728123808534006489e-01
		l5     = 2.30660745775561754067e-01
		l6     = 2.06975017800338417784e-01
		p1     = 1.66666666666666019037e-01
		p2     = -2.77777777770155933842e-03
		p3     = 6.61375632143793436117e-05
		p4     = -1.65339022054652515390e-06
		p5     = 4.13813679705723846039e-08
		lg2    = 6.93147180559945286227e-01
		lg2h   = 6.93147182464599609375e-01
		lg2l   = -1.90465429995776804525e-09
		ovt    = 8.0085662595372944372e-0017
		cp     = 9.61796693925975554329e-01
		cph    = 9.61796700954437255859e-01
		cpl    = -7.02846165095275826516e-09
		ivln2  = 1.44269504088896338700e+00
		ivln2h = 1.44269502162933349609e+00
		ivln2l = 1.92596299112661746887e-08
	)
	bp := [2]float64{1, 1.5}
	dph := [2]float64{0, 5.84962487220764160156e-01}
	dpl := [2]float64{0, 1.35003920212974897128e-08}

	hx, hy := hi(x), hi(y)
	ix, iy := hx&0x7fffffff, hy&0x7fffffff
	s := 1.0
	if hx < 0 {
		if y != math.Trunc(y) {
			return math.NaN()
		}
		if math.Abs(y) < two53 && int64(y)&1 == 1 {
			s = -1
		}
	}
	ax := math.Abs(x)
	var t1, t2 float64
	if iy > 0x41e00000 { // |y| > 2**31
		if iy > 0x43f00000 {
			if ix <= 0x3fefffff {
				if hy < 0 {
					return math.Inf(1)
				}
				return 0
			}
			if ix >= 0x3ff00000 {
				if hy > 0 {
					return math.Inf(1)
				}
				return 0
			}
		}
		if ix < 0x3fefffff {
			if hy < 0 {
				return s * huge * huge
			}
			return s * tiny * tiny
		}
		if ix > 0x3ff00000 {
			if hy > 0 {
				return s * huge * huge
			}
			return s * tiny * tiny
		}
		t := ax - 1
		w := (t * t) * (0.5 - t*(0.3333333333333333333333-t*0.25))
		u := float64(ivln2h * t)
		v := float64(t*ivln2l) - float64(w*ivln2)
		t1 = setLow0(u + v)
		t2 = v - (t1 - u)
	} else {
		n := int32(0)
		if ix < 0x00100000 {
			ax *= two53
			n -= 53
			ix = hi(ax)
		}
		n += ix>>20 - 0x3ff
		j := ix & 0x000fffff
		ix = j | 0x3ff00000
		k := 0
		if j <= 0x3988E {
		} else if j < 0xBB67A {
			k = 1
		} else {
			n++
			ix -= 0x00100000
		}
		ax = setHi(ax, ix)
		u := ax - bp[k]
		v := 1 / (ax + bp[k])
		ss := float64(u * v)
		sh := setLow0(ss)
		th := setHi(0, (ix>>1|0x20000000)+0x00080000+int32(k)<<18)
		tl := ax - (th - bp[k])
		sl := v * (float64(u-float64(sh*th)) - float64(sh*tl))
		s2 := float64(ss * ss)
		r := float64(s2*s2) * (l1 + s2*(l2+s2*(l3+s2*(l4+s2*(l5+s2*l6)))))
		r += sl * (sh + ss)
		s2 = float64(sh * sh)
		th = setLow0(3 + s2 + r)
		tl = r - ((th - 3) - s2)
		u = float64(sh * th)
		v = float64(sl*th) + float64(tl*ss)
		ph := setLow0(u + v)
		pl := v - (ph - u)
		zh := float64(cph * ph)
		zl := float64(cpl*ph) + float64(pl*cp) + dpl[k]
		t := float64(n)
		t1 = setLow0(((zh + zl) + dph[k]) + t)
		t2 = zl - (((t1 - t) - dph[k]) - zh)
	}
	y1 := setLow0(y)
	pl := float64((y-y1)*t1) + float64(y*t2)
	ph := float64(y1 * t1)
	z := pl + ph
	j, i := hi(z), int32(uint32(math.Float64bits(z)))
	if j >= 0x40900000 {
		if (j-0x40900000)|i != 0 || pl+ovt > z-ph {
			return s * huge * huge
		}
	} else if j&0x7fffffff >= 0x4090cc00 {
		if (int32(uint32(j)-0xc090cc00))|i != 0 || pl <= z-ph {
			return s * tiny * tiny
		}
	}
	i = j & 0x7fffffff
	k := i>>20 - 0x3ff
	n := int32(0)
	if i > 0x3fe00000 {
		n = j + (0x00100000 >> (k + 1))
		k = (n&0x7fffffff)>>20 - 0x3ff
		t := setHi(0, n&^(0x000fffff>>k))
		n = (n&0x000fffff | 0x00100000) >> (20 - k)
		if j < 0 {
			n = -n
		}
		ph -= t
	}
	t := setLow0(pl + ph)
	u := float64(t * lg2h)
	v := float64((pl-(t-ph))*lg2) + float64(t*lg2l)
	z = u + v
	w := v - (z - u)
	t = float64(z * z)
	t1 = z - t*(p1+t*(p2+t*(p3+t*(p4+t*p5))))
	r := (z*t1)/(t1-2) - (w + z*w)
	z = 1 - (r - z)
	return s * math.Ldexp(z, int(n))
}
