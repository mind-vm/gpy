def conv(v):
    try:
        return v + 1
    except TypeError:
        return None
try:
    "a" + 1
except TypeError as e:
    print("caught")
print(conv("x"), conv(1))
