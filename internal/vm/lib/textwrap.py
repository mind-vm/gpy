import re


def _chunks(text, break_on_hyphens):
    if break_on_hyphens:
        parts = re.split(r'(\s+|(?<=[\w!"\'&.,?])-{2,}(?=\w)|[^\s\w]*\w+[^0-9\W]-(?=\w+[^0-9\W]))', text)
    else:
        parts = re.split(r'(\s+)', text)
    return [c for c in parts if c]


def wrap(text, width=70, *, initial_indent='', subsequent_indent='', expand_tabs=True, tabsize=8,
         replace_whitespace=True, fix_sentence_endings=False, break_long_words=True, drop_whitespace=True,
         break_on_hyphens=True, max_lines=None, placeholder=' [...]'):
    if width <= 0:
        raise ValueError(f'invalid width {width!r} (must be > 0)')
    if expand_tabs:
        text = text.expandtabs(tabsize)
    if replace_whitespace:
        text = re.sub(r'[\t\n\x0b\x0c\r ]', ' ', text)
    chunks = _chunks(text, break_on_hyphens)
    chunks.reverse()
    lines = []
    while chunks:
        cur = []
        size = 0
        indent = subsequent_indent if lines else initial_indent
        room = width - len(indent)
        if drop_whitespace and not chunks[-1].strip() and lines:
            chunks.pop()
        while chunks and size + len(chunks[-1]) <= room:
            size += len(chunks[-1])
            cur.append(chunks.pop())
        if chunks and len(chunks[-1]) > room:
            space = max(room - size, 1) if room >= 1 else 1
            if break_long_words:
                cur.append(chunks[-1][:space])
                chunks[-1] = chunks[-1][space:]
            elif not cur:
                cur.append(chunks.pop())
            size = sum(map(len, cur))
        if drop_whitespace and cur and not cur[-1].strip():
            size -= len(cur.pop())
        if not cur:
            continue
        rest = not chunks or drop_whitespace and len(chunks) == 1 and not chunks[0].strip()
        if max_lines is None or len(lines) + 1 < max_lines or rest and size <= room:
            lines.append(indent + ''.join(cur))
            continue
        while cur:
            if cur[-1].strip() and size + len(placeholder) <= room:
                cur.append(placeholder)
                lines.append(indent + ''.join(cur))
                break
            size -= len(cur.pop())
        else:
            if lines:
                prev = lines[-1].rstrip()
                if len(prev) + len(placeholder) <= width:
                    lines[-1] = prev + placeholder
                    break
            lines.append(indent + placeholder.lstrip())
        break
    return lines


def fill(text, width=70, **kwargs):
    return '\n'.join(wrap(text, width, **kwargs))


def shorten(text, width, **kwargs):
    return fill(' '.join(text.strip().split()), width, max_lines=1, **kwargs)


def dedent(text):
    lines = text.split('\n')
    margin = None
    for line in lines:
        body = line.lstrip(' \t')
        if not body:
            continue
        indent = line[:len(line) - len(body)]
        if margin is None:
            margin = indent
        else:
            n = 0
            while n < len(margin) and n < len(indent) and margin[n] == indent[n]:
                n += 1
            margin = margin[:n]
    cut = len(margin or '')
    return '\n'.join(line[cut:] if line.strip(' \t') else '' for line in lines)


def indent(text, prefix, predicate=None):
    if predicate is None:
        predicate = str.strip
    return ''.join(prefix + line if predicate(line) else line for line in text.splitlines(True))


class TextWrapper:
    def __init__(self, width=70, **options):
        self.width = width
        for name, value in options.items():
            setattr(self, name, value)

    def wrap(self, text):
        options = dict(vars(self))
        return wrap(text, options.pop('width'), **options)

    def fill(self, text):
        return '\n'.join(self.wrap(text))
