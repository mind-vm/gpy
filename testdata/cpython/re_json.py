import re, json
print(re.findall(r"(\w+)@(\w+)\.com", "a@b.com, cc@dd.com"), re.sub(r"(\d+)", lambda m: str(int(m[1])*2), "a1b22"), re.split(r"[,;]\s*", "a, b;c"))
m = re.search(r"(?P<y>\d{4})-(?P<m>\d\d)", "on 2024-05-01"); print(m, m.groupdict(), m.span("m"))
print(re.sub(r"(?i)hello (?=w)", r"<\g<0>>", "Hello world hello x"), re.match(r"(a|ab)(c|bcd)(d*)", "abcd").groups())
print(re.findall(r"(?<!\d)\d{2}(?!\d)", "1 22 333 44"), re.sub("x*", "-", "abxd"), re.fullmatch(r"(\w)(\w)?\2\1", "abba"))
print(json.dumps({"a":[1,2.5,None,True],"ü":"é\n"}, indent=2), json.loads('{"x": [1, 2e3, "\\u00e9"], "y": {}}'))
try: json.loads('{"a": 1,}')
except json.JSONDecodeError as e: print(e)
print(re.split(r"(-)|x", "a-bxc"), re.findall(r"a*?b|(c)", "aabc"), re.compile("a.c", re.S|re.I))
