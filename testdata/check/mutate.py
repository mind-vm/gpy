def add(d):
    d["b"] = [1]
    d["c"] = {"k": 2}
t = {"a": 0}
add(t)
t["b"].append(2)
print(t["b"], t["c"]["k"], t["a"] + 1)
def fill(xs):
    xs.append("s")
l = [1, 2]
fill(l)
print(l[-1].upper())
e = {"n": 1}
alias = e
alias["name"] = "x"
print(e["name"].upper())
g = {"x": 1}
def later():
    g["y"] = "str"
later()
print(g["y"].upper())
