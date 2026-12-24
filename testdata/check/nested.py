tree = {"v": 1, "kids": [{"v": 2, "kids": []}]}
def total(t):
    return t["v"] + sum(total(k) for k in t["kids"])
print(total(tree))
matrix = [[0] * 3 for _ in range(2)]
matrix[1][2] = 1.5
matrix[0][0] = "x"
print(matrix, matrix[0][0].upper())
stack = [1]
stack.append((2, 3))
a, b = stack.pop()
print(a + b)
res = [None] * 3
res[0] = {"a": 1}
print(res[0]["a"])
pairs = dict(zip("ab", [1, 2]))
pairs.update(c=[3])
print(pairs["c"][0])
