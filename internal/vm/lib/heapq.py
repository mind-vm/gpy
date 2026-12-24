__all__ = ['heappush', 'heappop', 'heapify', 'heapreplace', 'heappushpop', 'nlargest', 'nsmallest', 'merge']


def _down(h, start, pos):
    item = h[pos]
    while pos > start:
        parent = (pos - 1) >> 1
        p = h[parent]
        if item < p:
            h[pos] = p
            pos = parent
        else:
            break
    h[pos] = item


def _up(h, pos):
    end = len(h)
    start = pos
    item = h[pos]
    child = 2 * pos + 1
    while child < end:
        right = child + 1
        if right < end and not h[child] < h[right]:
            child = right
        h[pos] = h[child]
        pos = child
        child = 2 * pos + 1
    h[pos] = item
    _down(h, start, pos)


def heappush(heap, item):
    heap.append(item)
    _down(heap, 0, len(heap) - 1)


def heappop(heap):
    last = heap.pop()
    if heap:
        first = heap[0]
        heap[0] = last
        _up(heap, 0)
        return first
    return last


def heapreplace(heap, item):
    first = heap[0]
    heap[0] = item
    _up(heap, 0)
    return first


def heappushpop(heap, item):
    if heap and heap[0] < item:
        item, heap[0] = heap[0], item
        _up(heap, 0)
    return item


def heapify(x):
    for i in reversed(range(len(x) // 2)):
        _up(x, i)


def nsmallest(n, iterable, key=None):
    return sorted(iterable, key=key)[:max(n, 0)]


def nlargest(n, iterable, key=None):
    return sorted(iterable, key=key, reverse=True)[:max(n, 0)]


def merge(*iterables, key=None, reverse=False):
    heads = []
    for order, it in enumerate(map(iter, iterables)):
        for value in it:
            heads.append((value, order, it))
            break
    k = (lambda v: v) if key is None else key
    while heads:
        best = 0
        for i in range(1, len(heads)):
            a, b = k(heads[i][0]), k(heads[best][0])
            if (b < a) if reverse else (a < b):
                best = i
        value, order, it = heads[best]
        yield value
        for value in it:
            heads[best] = (value, order, it)
            break
        else:
            del heads[best]
