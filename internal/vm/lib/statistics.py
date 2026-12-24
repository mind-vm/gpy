import _statistics
import math
from collections import Counter


class StatisticsError(ValueError):
    pass


def _data(data):
    values = list(data)
    for v in values:
        if not isinstance(v, (int, float)):
            raise TypeError(f"can't convert type '{type(v).__name__}' to numerator/denominator")
    return values


def mean(data):
    values = _data(data)
    if not values:
        raise StatisticsError('mean requires at least one data point')
    return _statistics.mean(values)


def fmean(data, weights=None):
    values = [float(v) for v in data]
    if weights is None:
        if not values:
            raise StatisticsError('fmean requires at least one data point')
        return math.fsum(values) / len(values)
    w = list(weights)
    if len(w) != len(values):
        raise StatisticsError('data and weights must be the same length')
    den = math.fsum(w)
    if not den:
        raise StatisticsError('sum of weights must be non-zero')
    return math.fsum(a * b for a, b in zip(values, w)) / den


def geometric_mean(data):
    values = [float(v) for v in data]
    if not values:
        raise StatisticsError('Must have a non-empty dataset')
    if any(v < 0 for v in values):
        raise StatisticsError('No negative inputs allowed')
    if any(v == 0 for v in values):
        return 0.0
    return math.exp(math.fsum(map(math.log, values)) / len(values))


def harmonic_mean(data, weights=None):
    values = _data(data)
    if not values:
        raise StatisticsError('harmonic_mean requires at least one data point')
    w = [1] * len(values) if weights is None else list(weights)
    if len(w) != len(values):
        raise StatisticsError('Number of weights does not match data size')
    if any(v < 0 for v in values):
        raise StatisticsError('harmonic mean does not support negative values')
    if any(v == 0 for v in values):
        return 0
    return math.fsum(w) / math.fsum(a / b for a, b in zip(w, values))


def median(data):
    s = sorted(data)
    n = len(s)
    if n == 0:
        raise StatisticsError('no median for empty data')
    if n % 2:
        return s[n // 2]
    return (s[n // 2 - 1] + s[n // 2]) / 2


def median_low(data):
    s = sorted(data)
    if not s:
        raise StatisticsError('no median for empty data')
    return s[(len(s) - 1) // 2]


def median_high(data):
    s = sorted(data)
    if not s:
        raise StatisticsError('no median for empty data')
    return s[len(s) // 2]


def mode(data):
    pairs = Counter(data).most_common(1)
    if not pairs:
        raise StatisticsError('no mode for empty data')
    return pairs[0][0]


def multimode(data):
    counts = Counter(data)
    if not counts:
        return []
    top = max(counts.values())
    return [v for v, n in counts.items() if n == top]


def _var(values, center, ddof):
    return _statistics.variance(values, center, ddof)


def variance(data, xbar=None):
    values = _data(data)
    if len(values) < 2:
        raise StatisticsError('variance requires at least two data points')
    return _var(values, xbar, 1)


def pvariance(data, mu=None):
    values = _data(data)
    if not values:
        raise StatisticsError('pvariance requires at least one data point')
    return _var(values, mu, 0)


def stdev(data, xbar=None):
    values = _data(data)
    if len(values) < 2:
        raise StatisticsError('stdev requires at least two data points')
    return _statistics.variance(values, xbar, 1, True)


def pstdev(data, mu=None):
    values = _data(data)
    if not values:
        raise StatisticsError('pstdev requires at least one data point')
    return _statistics.variance(values, mu, 0, True)


def quantiles(data, *, n=4, method='exclusive'):
    if n < 1:
        raise StatisticsError('n must be at least 1')
    s = sorted(data)
    ld = len(s)
    if ld < 2:
        if ld == 1:
            return s * (n - 1)
        raise StatisticsError('must have at least one data point')
    out = []
    if method == 'inclusive':
        m = ld - 1
        for i in range(1, n):
            j, d = divmod(i * m, n)
            out.append((s[j] * (n - d) + s[j + 1] * d) / n)
        return out
    if method == 'exclusive':
        m = ld + 1
        for i in range(1, n):
            j = min(max(i * m // n, 1), ld - 1)
            d = i * m - j * n
            out.append((s[j - 1] * (n - d) + s[j] * d) / n)
        return out
    raise ValueError(f'Unknown method: {method!r}')


def _pairs(x, y, name):
    x, y = list(x), list(y)
    if len(x) != len(y):
        raise StatisticsError(f'{name} requires that both inputs have same number of data points')
    if len(x) < 2:
        raise StatisticsError(f'{name} requires at least two data points')
    mx, my = math.fsum(x) / len(x), math.fsum(y) / len(y)
    return [v - mx for v in x], [v - my for v in y], mx, my


def covariance(x, y, /):
    dx, dy, _, _ = _pairs(x, y, 'covariance')
    return math.sumprod(dx, dy) / (len(dx) - 1)


def correlation(x, y, /, *, method='linear'):
    dx, dy, _, _ = _pairs(x, y, 'correlation')
    den = math.sqrt(math.sumprod(dx, dx) * math.sumprod(dy, dy))
    if den == 0:
        raise StatisticsError('at least one of the inputs is constant')
    return math.sumprod(dx, dy) / den


def linear_regression(x, y, /, *, proportional=False):
    from collections import namedtuple
    result = namedtuple('LinearRegression', ('slope', 'intercept'))
    dx, dy, mx, my = _pairs(x, y, 'linear regression')
    sxx = math.sumprod(dx, dx)
    if sxx == 0:
        raise StatisticsError('x is constant')
    slope = math.sumprod(dx, dy) / sxx
    return result(slope=slope, intercept=my - slope * mx)
