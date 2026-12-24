"""JavaScript against Python for writing files. See RULE.md.

  python3 wtest.py selftest       check the harness, no model calls
  python3 wtest.py 0              first repetition (60 tasks)
  python3 wtest.py 1,2            the others
  python3 wtest.py 0 python-short one repetition of one arm
  python3 wtest.py show | rejudge
"""
import concurrent.futures as cf, json, os, re, subprocess, sys, threading, time, urllib.error, urllib.request
import edits, files
os.chdir(os.path.dirname(os.path.abspath(__file__)))
LIMIT = 950_000; EST = 9000; MAXOUT = 6000  # tokens: hard stop; reserved per call in flight; per reply
OUT = 'res.jsonl'; ARMS = ('js', 'js-lines', 'python')  # the arms of RULE.md
ALL = ARMS + ('python-short',)  # shorter prompt written after the test, with the two hints that were missing
P = {'js': open('prompt-js.txt').read().split('\n## Tool: javascript')[0].rstrip() + '\n', 'python': open('prompt-py.txt').read(), 'python-short': open('prompt-py-short.txt').read()}
OLD = '/** Create or replace a file, making parent directories as needed. Returns true. */\ndeclare function writeFile(path: string, content: string)'
assert P['js'].count(OLD) == 1
P['js-lines'] = P['js'].replace(OLD, '/** Create or replace a file from its lines, one entry per line; the line breaks are added, an entry must not hold one. Makes parent directories as needed. Returns true. */\ndeclare function writeFile(path: string, lines: string[])')
HINT = '\n\nRETRY HINT: A backtick inside a template literal closes it early. Escape it as \\`, or write the file without that piece and add it with a second call in quotes of another kind.'
CHECK = {'.go': ['gofmt', '-e'], '.sh': ['bash', '-n'], '.py': ['python3', '-I', '-W', 'ignore', '-c', 'import ast,sys;ast.parse(sys.stdin.read())'], '.js': ['node', '--check', '-']}
sh = lambda c, i: subprocess.run(c, input=i, capture_output=True, text=True)
bare = lambda x: re.sub(r'\\+[nt]|[\\`"\'\s]', '', x)

# One list of tasks: (kind, name, file, messages, files before, needed lines, lines to keep)
TASKS = [('new', t[0], t[0], [{'role': 'user', 'content': files.ask(t)}], {}, t[2], []) for t in files.T]
for t in edits.T:
    keep = [l for l in t[3].split('\n') if l.strip() and not any(g in l for g in t[5])]
    TASKS.append(('edit', t[0], t[1], edits.messages(t), {t[1]: t[3]}, t[4], keep))
QUOTES = {i for i, t in enumerate(TASKS) if any('"""' in n or "'''" in n for n in t[5] + list(t[4].values()))}


def language(arm): return 'python' if arm.startswith('python') else 'javascript'


def tools(arm):
    l = language(arm); title = 'Python' if l == 'python' else 'JavaScript'
    return [{'type': 'function', 'function': {'name': l, 'description': f"Run one {title} script in the sandbox. Returns what the script {'prints' if l == 'python' else 'logs'}.",
             'parameters': {'type': 'object', 'properties': {'code': {'type': 'string', 'description': 'The script.'}}, 'required': ['code']}}}]


def messages(arm, t):
    ms = json.loads(json.dumps(t[3]))
    for m in ms:  # the earlier call that read the file
        for c in m.get('tool_calls', []):
            c['function']['name'] = language(arm)
            if language(arm) == 'python':
                c['function']['arguments'] = json.dumps({'code': f'note("I read the file first, then I make the change.")\nprint(read_file("{t[2]}"))'})
    return [{'role': 'system', 'content': P[arm]}] + ms


def judge(arm, t, code, before):
    """Returns (verdict, why, files, warnings)."""
    kind, _, f, _, orig, need, keep = t
    if language(arm) == 'python':
        x = sh(['./pyrun.bin'], json.dumps(dict(code=code, files=before)))
    else:
        x = sh(['node', 'run.js'], json.dumps(dict(code=code, files=before, lines=False, writeLines=arm == 'js-lines')))
    r = json.loads(x.stdout); warn = r.get('warnings') or []; now = r['files']
    if r['err']: return 'loud', r['err'], now, warn
    c = now.get(f) or next((v for k, v in now.items() if os.path.basename(k) == f), None)
    if c is None or c == orig.get(f): return 'none', '', now, warn
    miss = [n for n in need + keep if n.strip() not in c and n.strip().replace('\\"', '"') not in c]
    hit = [n for n in miss if bare(n) and bare(n) in bare(c)]
    if hit: return 'silent', 'damaged: ' + hit[0], now, warn
    ck = CHECK.get(os.path.splitext(f)[1])
    if ck:
        p = sh(ck, c)
        if p.returncode: return 'silent', p.stderr.strip()[-200:], now, warn
    if miss: return 'other', 'missing: ' + miss[0], now, warn
    return 'ok', '', now, warn


class Stop(Exception): pass
lock = threading.Lock(); spent = held = 0; stop = ''


def call(arm, ms):
    global spent, held, stop
    with lock:
        if stop: raise Stop(stop)
        if spent + held + EST > LIMIT: stop = 'token limit'; raise Stop(stop)
        held += EST
    got = 0
    try:
        for i in range(4):
            try:
                body = dict(model='glm-5.3-flash', max_tokens=MAXOUT, messages=ms, tools=tools(arm))
                q = urllib.request.Request('https://api.melious.ai/v1/chat/completions', json.dumps(body).encode(),
                                           {'Authorization': 'Bearer ' + os.environ['MELIOUS_API_KEY'], 'Content-Type': 'application/json', 'User-Agent': 'probe'})
                o = json.load(urllib.request.urlopen(q, timeout=90)); got = o['usage']['total_tokens']; return o
            except urllib.error.HTTPError as e:
                m = e.read().decode(errors='replace')[:300]
                if 'insufficient' in m or e.code in (401, 402, 403): stop = f'refused: {e.code} {m}'; raise Stop(stop)
                if i == 3: raise
                time.sleep(4 * 2**i)
    finally:
        with lock: held -= EST; spent += got


def one(job):
    arm, ti, rep = job; t = TASKS[ti]; ms = messages(arm, t); now = dict(t[4]); tries = []
    for _ in (1, 2):  # a refused script gets its error and one more try
        o = call(arm, ms); m = o['choices'][0]['message']; u = o['usage']
        tc = (m.get('tool_calls') or [None])[0]; args = tc['function']['arguments'] if tc else '{}'; warn = []
        try: v, why, now, warn = judge(arm, t, json.loads(args).get('code') or '', now)
        except ValueError: v, why = 'loud', 'bad JSON'
        tries.append(dict(verdict=v, why=why[:300], warnings=warn, inp=u['prompt_tokens'], out=u['completion_tokens'], args=args))
        if v != 'loud' or not tc: break
        hint = HINT if language(arm) != 'python' and 'SyntaxError' in why else ''
        ms = ms + [{'role': 'assistant', 'content': m.get('content') or '', 'tool_calls': [tc]},
                   {'role': 'tool', 'tool_call_id': tc['id'], 'content': 'Error: ' + why + hint + '\n(state is unchanged — fix and retry.)'}]
    with lock: open(OUT, 'a').write(json.dumps(dict(arm=arm, task=ti, name=t[1], rep=rep, tries=tries)) + '\n')


def load(): return [json.loads(l) for l in open(OUT)] if os.path.exists(OUT) else []


def show():
    R = load(); fails = {}
    for title, sel in (('all', lambda r: True), ('new files', lambda r: TASKS[r['task']][0] == 'new'), ('edits', lambda r: TASKS[r['task']][0] == 'edit'),
                       ('with triple quotes', lambda r: r['task'] in QUOTES), ('without', lambda r: r['task'] not in QUOTES)):
        print(title)
        for a in [a for a in ALL if any(r['arm'] == a for r in R)]:
            x = [r['tries'] for r in R if r['arm'] == a and sel(r)]; c = lambda v: sum(t[0]['verdict'] == v for t in x); n = len(x) or 1
            two = [t[1]['verdict'] for t in x if len(t) > 1]; bad = c('loud') + c('silent')
            if title == 'all': fails[a] = (bad, len(x))
            print(f"  {a:9} n={len(x):3} failures {bad:3} (loud {c('loud')}, silent {c('silent')})  ok {c('ok')} other {c('other')} none {c('none')}  second try ok {two.count('ok')}/{len(two)}"
                  f"  silent but warned {sum(t[0]['verdict'] == 'silent' and 'newline-escape' in t[0]['warnings'] for t in x)}  out {sum(t[0]['out'] for t in x) // n}")
    print('tokens', sum(t['inp'] + t['out'] for r in R for t in r['tries']))
    if all(fails[a][1] == 60 for a in ARMS):
        d = fails['python'][0] - fails['js-lines'][0]
        print('decision:', 'Python is worth it' if d <= -6 else 'Python is rejected for writing files' if d >= 6 else 'no difference')


def selftest():
    bad = 0
    def check(what, ok):
        nonlocal bad
        if not ok: bad += 1; print('FAIL', what)
    # the Python prompt holds no JavaScript, and its stubs are valid Python
    left = [w for a in ALL if language(a) == 'python' for w in re.findall(r'(?i)javascript|typescript|declare |console\.|JSON\.(?:parse|stringify)|\blog\(|require\(|=>|\bconst \b|\bawait\b|Promise|[a-z]+(?:File|Json|Urls|Dir)\b', P[a])]
    check(f'JavaScript in the Python prompt: {left}', not left)
    stubs = re.search(r'```python\n(.*?)\n```', P['python'], re.S)[1]
    import ast; ast.parse(stubs)
    # what the executor offers has the parameters the prompt declares
    go = open('pyrun/main.go').read()
    for d in re.findall(r'"def (\w+)\((.*?)\) ->', go):
        want = [x.arg for x in next(f for f in ast.parse(stubs).body if isinstance(f, ast.FunctionDef) and f.name == d[0]).args.args]
        have = re.findall(r'(?:^|, )(\w+)(?=:|,|$|\s*=)', d[1])
        check(f'parameters of {d[0]}: {want} {have}', want == have)
    short = set(re.findall(r'^def (\w+)', P['python-short'], re.M)); offered = set(re.findall(r'"def (\w+)', go))
    check(f'the short prompt declares what exists: {short ^ offered}', short == offered)
    js = {re.sub('[A-Z]', lambda m: '_' + m[0].lower(), n) for n in re.findall(r'declare function (\w+)', P['js'])} - {'log', 'require'}
    py = set(re.findall(r'^def (\w+)', stubs, re.M)); js = {{'exec': 'run', 'ai_j_s_o_n': 'ai_json', 'ask': 'ask_confirm'}.get(n, n) for n in js}
    check(f'functions missing in Python: {js - py}', js <= py)
    for a in ALL: print(f'{a}: prompt {len(P[a])} characters')
    # what a script writes arrives exactly, for every task and arm
    for t in TASKS:
        kind, name, f, _, orig, need, keep = t
        body = (orig.get(f, '').rstrip('\n') + '\n' if kind == 'edit' else '') + '\n'.join(need) + '\n'
        for a in ALL:
            lines = json.dumps(body.rstrip('\n').split('\n')) if a == 'js-lines' else json.dumps(body)
            code = f'write_file({f!r}, {body!r})' if language(a) == 'python' else f'writeFile({json.dumps(f)}, {lines})'
            v, why, now, _ = judge(a, t, code, dict(orig))
            check(f'{a} {name}: {v} {why}', now.get(f) == body and v in ('ok', 'silent') and not why.startswith('damaged'))
        # and damage is recognised: \n turned into a line break
        broken = body.replace('\\n', '\n').replace('\\t', '\t')
        if broken != body:
            v, why, _, _ = judge('python', t, f'write_file({f!r}, {broken!r})', dict(orig)); check(f'damage in {name} not seen: {v} {why}', v == 'silent')
    check('syntax error', judge('js', TASKS[0], 'writeFile("slug.go", `a`b`)', {})[0] == 'loud' and judge('python', TASKS[0], 'write_file("slug.go", """a"b"""")', {})[0] == 'loud')
    check('warning', judge('python', TASKS[0], 'write_file("slug.go", """a\nb\\n""")', {})[3] == ['newline-escape'])
    for a in ALL:
        m = json.dumps(messages(a, TASKS[-1])[1:]) + json.dumps(tools(a)); check(f'history of {a}', ('readFile' in m) == (language(a) != 'python') and ('"javascript"' in m) == (language(a) != 'python'))
    print('selftest', 'failed' if bad else 'ok', f'({len(TASKS)} tasks, {len(QUOTES)} with triple quotes)')
    return bad


if __name__ == '__main__':
    subprocess.run(['go', 'build', '-o', 'pyrun.bin', './pyrun'], check=True)
    cmd = sys.argv[1] if len(sys.argv) > 1 else 'selftest'
    if cmd == 'selftest': sys.exit(selftest())
    if cmd == 'rejudge':
        R = load()
        for r in R:
            t = TASKS[r['task']]; now = dict(t[4])
            for y in r['tries']:
                try: v, why, now, w = judge(r['arm'], t, json.loads(y['args']).get('code') or '', now)
                except ValueError: v, why, w = 'loud', 'bad JSON', []
                if v != y['verdict']: print(r['arm'], r['name'], y['verdict'], '->', v)
                y.update(verdict=v, why=why[:300], warnings=w)
        open(OUT, 'w').write(''.join(json.dumps(r) + '\n' for r in R))
    elif cmd != 'show':
        if not os.environ.get('MELIOUS_API_KEY'): sys.exit('MELIOUS_API_KEY is not set')
        if selftest(): sys.exit(1)
        done = {(r['arm'], r['task'], r['rep']) for r in load()}; spent = sum(t['inp'] + t['out'] for r in load() for t in r['tries'])
        J = [(a, t, int(rep)) for rep in cmd.split(',') for t in range(len(TASKS)) for a in (sys.argv[2].split(',') if len(sys.argv) > 2 else ARMS) if (a, t, int(rep)) not in done]; t0 = time.time()
        with cf.ThreadPoolExecutor(6) as ex:
            F = [ex.submit(one, j) for j in J]; failed = [repr(f.exception()) for f in F if f.exception()]
        print(len(J), 'tasks,', len(failed), 'failed', failed[:1], f'{time.time() - t0:.0f}s, spent {spent}')
    show()
