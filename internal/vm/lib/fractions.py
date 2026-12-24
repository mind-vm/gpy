import math
import re
from decimal import Decimal

__all__ = ['Fraction']

_FORMAT = re.compile(r'\s*([-+]?)(?:(\d[\d_]*)/(\d[\d_]*)|(\d[\d_]*)?(?:\.(\d[\d_]*)?)?(?:[eE]([-+]?\d+))?)\s*')


def _parse(text):
    m = _FORMAT.fullmatch(text)
    if not m or not (m[2] or m[4] or m[5]):
        raise ValueError(f'Invalid literal for Fraction: {text!r}')
    if m[2]:
        n, d = int(m[2]), int(m[3])
    else:
        digits = (m[5] or '').replace('_', '')
        n, d = int((m[4] or '0') + digits), 10 ** len(digits)
        exp = int(m[6] or 0)
        if abs(exp) > 100_000:
            raise ValueError('exponent is too large for Fraction')
        if exp >= 0:
            n *= 10 ** exp
        else:
            d *= 10 ** -exp
    return (-n if m[1] == '-' else n), d


def _ratio(x):
    if isinstance(x, Fraction):
        return x._n, x._d
    if isinstance(x, int):
        return int(x), 1
    return None


class Fraction:
    __slots__ = ('_n', '_d')

    def __init__(self, numerator=0, denominator=None):
        if denominator is None:
            if (r := _ratio(numerator)) is not None:
                n, d = r
            elif isinstance(numerator, (float, Decimal)):
                n, d = numerator.as_integer_ratio()
            elif isinstance(numerator, str):
                n, d = _parse(numerator)
            else:
                raise TypeError('argument should be a string or a Rational instance or have the as_integer_ratio() method')
        else:
            a, b = _ratio(numerator), _ratio(denominator)
            if a is None or b is None:
                raise TypeError('both arguments should be Rational instances')
            n, d = a[0] * b[1], a[1] * b[0]
        if d == 0:
            raise ZeroDivisionError(f'Fraction({n}, 0)')
        g = math.gcd(n, d)
        if d < 0:
            g = -g
        self._n, self._d = n // g, d // g

    @classmethod
    def from_float(cls, f):
        if not isinstance(f, (int, float)):
            raise TypeError(f'Fraction.from_float() only takes floats, not {f!r} ({type(f).__name__})')
        return cls(f)

    @classmethod
    def from_decimal(cls, d):
        if not isinstance(d, (int, Decimal)):
            raise TypeError(f'Fraction.from_decimal() only takes Decimals, not {d!r} ({type(d).__name__})')
        return cls(d)

    @property
    def numerator(self):
        return self._n

    @property
    def denominator(self):
        return self._d

    def is_integer(self):
        return self._d == 1

    def as_integer_ratio(self):
        return self._n, self._d

    def limit_denominator(self, max_denominator=1000000):
        if max_denominator < 1:
            raise ValueError('max_denominator should be at least 1')
        if self._d <= max_denominator:
            return Fraction(self)
        # The last convergent of the continued fraction that fits, or the
        # semiconvergent after it, whichever is closer.
        p0, q0, p1, q1 = 0, 1, 1, 0
        n, d = self._n, self._d
        while True:
            a = n // d
            q2 = q0 + a * q1
            if q2 > max_denominator:
                break
            p0, q0, p1, q1 = p1, q1, p0 + a * p1, q2
            n, d = d, n - a * d
        k = (max_denominator - q0) // q1
        if 2 * d * (q0 + k * q1) <= self._d:
            return Fraction(p1, q1)
        return Fraction(p0 + k * p1, q0 + k * q1)

    def __repr__(self):
        return f'Fraction({self._n}, {self._d})'

    def __str__(self):
        return str(self._n) if self._d == 1 else f'{self._n}/{self._d}'

    def __format__(self, spec):
        if not spec:
            return str(self)
        if spec[-1] in 'eEfFgG%':
            # Exact enough for every precision in use.
            from decimal import localcontext
            with localcontext() as ctx:
                ctx.prec = len(str(abs(self._n) // self._d)) + 60
                text = format(Decimal(self._n) / Decimal(self._d), spec)
                return re.sub(r'([eE][-+])(\d)(?!\d)', r'\g<1>0\2', text)
        return format(str(self), spec if spec[-1] not in '<>^=' and ('<' in spec or '^' in spec or '>' in spec) else '>' + spec)

    def __add__(self, other):
        if (r := _ratio(other)) is not None:
            return Fraction(self._n * r[1] + r[0] * self._d, self._d * r[1])
        return float(self) + other if isinstance(other, float) else NotImplemented

    __radd__ = __add__

    def __sub__(self, other):
        if (r := _ratio(other)) is not None:
            return Fraction(self._n * r[1] - r[0] * self._d, self._d * r[1])
        return float(self) - other if isinstance(other, float) else NotImplemented

    def __rsub__(self, other):
        return -self + other

    def __mul__(self, other):
        if (r := _ratio(other)) is not None:
            return Fraction(self._n * r[0], self._d * r[1])
        return float(self) * other if isinstance(other, float) else NotImplemented

    __rmul__ = __mul__

    def __truediv__(self, other):
        if (r := _ratio(other)) is not None:
            if r[0] == 0:
                raise ZeroDivisionError('Fraction(1, 0)')
            return Fraction(self._n * r[1], self._d * r[0])
        return float(self) / other if isinstance(other, float) else NotImplemented

    def __rtruediv__(self, other):
        if (r := _ratio(other)) is not None:
            if self._n == 0:
                raise ZeroDivisionError('Fraction(1, 0)')
            return Fraction(r[0] * self._d, r[1] * self._n)
        return other / float(self) if isinstance(other, float) else NotImplemented

    def __floordiv__(self, other):
        if (r := _ratio(other)) is not None:
            return (self._n * r[1]) // (self._d * r[0])
        return float(self) // other if isinstance(other, float) else NotImplemented

    def __rfloordiv__(self, other):
        if (r := _ratio(other)) is not None:
            return (r[0] * self._d) // (r[1] * self._n)
        return other // float(self) if isinstance(other, float) else NotImplemented

    def __mod__(self, other):
        if (r := _ratio(other)) is not None:
            return Fraction((self._n * r[1]) % (r[0] * self._d), self._d * r[1])
        return float(self) % other if isinstance(other, float) else NotImplemented

    def __rmod__(self, other):
        if (r := _ratio(other)) is not None:
            return Fraction((r[0] * self._d) % (self._n * r[1]), self._d * r[1])
        return other % float(self) if isinstance(other, float) else NotImplemented

    def __divmod__(self, other):
        q = self // other
        return q if q is NotImplemented else (q, self % other)

    def __rdivmod__(self, other):
        return other // self, other % self

    def __pow__(self, other):
        if (r := _ratio(other)) is not None:
            if r[1] != 1:
                return float(self) ** (r[0] / r[1])
            if r[0] >= 0:
                return Fraction(self._n ** r[0], self._d ** r[0])
            if self._n == 0:
                raise ZeroDivisionError(f'Fraction({self._d ** -r[0]}, 0)')
            return Fraction(self._d ** -r[0], self._n ** -r[0])
        return float(self) ** other if isinstance(other, float) else NotImplemented

    def __rpow__(self, other):
        if self._d == 1 and self._n >= 0:
            return other ** self._n
        return other ** float(self)

    def __neg__(self):
        return Fraction(-self._n, self._d)

    def __pos__(self):
        return Fraction(self._n, self._d)

    def __abs__(self):
        return Fraction(abs(self._n), self._d)

    def __int__(self):
        return self._n // self._d if self._n >= 0 else -(-self._n // self._d)

    __trunc__ = __int__

    def __float__(self):
        return self._n / self._d

    def __bool__(self):
        return self._n != 0

    def __floor__(self):
        return self._n // self._d

    def __ceil__(self):
        return -(-self._n // self._d)

    def __round__(self, ndigits=None):
        if ndigits is None:
            q, r = divmod(self._n, self._d)
            return q + (2 * r > self._d or 2 * r == self._d and q % 2)
        shift = 10 ** abs(ndigits)
        if ndigits > 0:
            return Fraction(round(self * shift), shift)
        return Fraction(round(self / shift) * shift)

    def __hash__(self):
        if self._d == 1:
            return hash(self._n)
        try:
            f = self._n / self._d
        except OverflowError:
            return hash((self._n, self._d))
        return hash(f) if f.as_integer_ratio() == (self._n, self._d) else hash((self._n, self._d))

    def __eq__(self, other):
        if (r := _ratio(other)) is not None:
            return (self._n, self._d) == r
        if isinstance(other, float):
            return math.isfinite(other) and other.as_integer_ratio() == (self._n, self._d)
        return NotImplemented

    def _compare(self, other, op):
        if isinstance(other, float):
            if not math.isfinite(other):
                return op(0.0, other)
            other = Fraction(other)
        if (r := _ratio(other)) is None:
            return NotImplemented
        return op(self._n * r[1], r[0] * self._d)

    def __lt__(self, other):
        return self._compare(other, lambda a, b: a < b)

    def __le__(self, other):
        return self._compare(other, lambda a, b: a <= b)

    def __gt__(self, other):
        return self._compare(other, lambda a, b: a > b)

    def __ge__(self, other):
        return self._compare(other, lambda a, b: a >= b)
