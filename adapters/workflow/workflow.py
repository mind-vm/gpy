"""The vocabulary of a workflow. Its functions are thin: what they do is done
by the functions of module wf, which the engine provides to every language.
They must call them in the same order for the same script, because a script
that waited runs again from the top and gets the earlier answers by position.
"""

import wf

_MAX_TIMEOUT = 365 * 86_400_000
_UNITS = {"ms": 1, "s": 1000, "m": 60_000, "h": 3_600_000, "d": 86_400_000}
_DECLINED = "wf.approve: the user declined this"

_stage = None
# The agents started by the branches of a running all_of or race, or None.
_collecting = None


class WorkflowTimeout(Exception):
    """agent, all_of or race did not end in time. Agents still running were killed."""


class AgentError(Exception):
    """An agent failed or was killed."""


class _Pending:
    def __init__(self, id: str, name: str):
        self.id = id
        self.name = name


def _ms(what: str, duration):
    if duration is None:
        return None
    number, factor = duration, 1
    if isinstance(duration, str):
        text = duration.strip()
        digits = text.rstrip("abcdefghijklmnopqrstuvwxyz")
        factor = _UNITS.get(text[len(digits):])
        try:
            number = float(digits)
        except ValueError:
            factor = None
    if factor is None or isinstance(number, bool) or not isinstance(number, (int, float)):
        raise ValueError(f'{what}: expected a duration like "30d", "12h", "15m", "10s" or "500ms", got {duration!r}')
    ms = round(number * factor)
    if not 1 <= ms <= _MAX_TIMEOUT:
        raise ValueError(f"{what} must be between 1ms and 365 days, got {duration!r}")
    return ms


def stage(name: str) -> None:
    global _stage
    wf.stage(name)
    _stage = name


def when(label: str, condition):
    if not isinstance(label, str) or label == "":
        raise ValueError("when: the first argument is a label for the branch, a non-empty string")
    wf.branch(label, bool(condition))
    return condition


def version() -> int:
    return wf.version()


def correlate(key: str) -> None:
    wf.correlate(key)


def continue_as_new(input=None) -> None:
    wf.continue_as_new(input)


def _plan(what: str, remind, then, postpone):
    """What to do about a question nobody answers. None if the script says
    nothing: a question asked before there were plans has to match its record."""
    if remind is None and then is None and postpone is None:
        return None
    plan = {}
    if remind is not None:
        plan["remind"] = _ms(f"{what}: remind", remind)
    if postpone is not None:
        # 0 forbids to postpone.
        plan["postpone"] = 0 if postpone == 0 else _ms(f"{what}: postpone", postpone)
    if then is not None:
        steps = []
        for step in then if isinstance(then, list) else [then]:
            if not isinstance(step, dict):
                raise ValueError(f'{what}: then says who is asked next and how long, as {{"role": "lead", "ttl": "1d"}}, got {step!r}')
            step = dict(step)
            for key in ("ttl", "remind"):
                if step.get(key) is not None:
                    step[key] = _ms(f"{what}: {key} in then", step[key])
            steps.append(step)
        plan["then"] = steps
    return plan


def approve(role: str, data=None, ttl=None, remind=None, then=None, postpone=None) -> bool:
    ms, plan = _ms("approve: ttl", ttl), _plan("approve", remind, then, postpone)
    try:
        return wf.approve(role, data, ms, plan)
    except RuntimeError as e:
        # Anything else is a mistake and stays an error: a typo in a role must
        # not read as "no".
        if str(e).startswith(_DECLINED):
            return False
        raise


def review(role: str, data: dict, edit=None, confirm=None, ttl=None, remind=None, then=None, postpone=None) -> dict:
    return wf.review(role, data, _ms("review: ttl", ttl), edit or [], confirm or [], _plan("review", remind, then, postpone))


def signal(name: str, timeout=None):
    answer = wf.signal(name, _ms("signal: timeout", timeout))
    return None if answer["timedOut"] else answer["payload"]


def _value(name: str, result: dict):
    if result["ok"]:
        return result.get("value")
    how = "was killed" if result.get("status") == "killed" else "failed"
    why = f": {result['error']}" if result.get("error") else ""
    raise AgentError(f'agent("{name}") {how}{why}')


def agent(name: str, input=None, budget_micros=None, timeout=None):
    ms = _ms("agent: timeout", timeout)
    if ms is not None and _collecting is not None:
        raise ValueError("agent: in all_of and race the timeout belongs to the group, as all_of([...], timeout=...)")
    options = None if budget_micros is None else {"budgetMicros": budget_micros}
    id = wf.spawn(name, input, options, _stage)
    if _collecting is not None:
        pending = _Pending(id, name)
        _collecting.append(pending)
        return pending
    answer = wf.wait("all", [id], _stage, ms)
    if answer.get("timedOut"):
        raise WorkflowTimeout(f'agent("{name}") timed out after {ms}ms and was killed')
    return _value(name, answer["results"][0])


def _parallel(kind: str, branches, timeout):
    global _collecting
    branches = [b for b in branches]
    if not all(callable(b) for b in branches):
        raise ValueError(f"{kind}: the first argument is a list of functions, as {kind}([lambda: agent(name, input), ...])")
    ms = _ms(f"{kind}: timeout", timeout)
    if not branches:
        if kind == "race":
            raise ValueError("race: needs at least one branch")
        return []
    outer, handles, values = _collecting, [], []
    _collecting = handles
    try:
        for i, branch in enumerate(branches):
            before = len(handles)
            value = branch()
            started = len(handles) - before
            if started == 0 and kind == "all_of":
                values.append(value)
                continue
            if started != 1 or value is not handles[before]:
                raise ValueError(
                    f"{kind}: branch {i} must start exactly one agent and return it, as lambda: agent(name, input); "
                    f"it started {started}. Put anything else before the {kind}() call"
                )
            values.append(value)
    except Exception:
        # A script that catches this must not be left paying for agents
        # nobody reads.
        _collecting = outer
        if handles:
            wf.wait("cancel", [h.id for h in handles], _stage)
        raise
    finally:
        _collecting = outer
    if not handles:
        return values
    answer = wf.wait("race" if kind == "race" else "all", [h.id for h in handles], _stage, ms)
    if answer.get("timedOut"):
        raise WorkflowTimeout(f"{kind}() timed out after {ms}ms; the agents still running were killed")
    if kind == "race":
        i = answer["winner"]
        return {"index": i, "value": _value(handles[i].name, answer["results"][i])}
    results = iter(answer["results"])
    return [_value(v.name, next(results)) if isinstance(v, _Pending) else v for v in values]


def all_of(branches, timeout=None) -> list:
    return _parallel("all_of", branches, timeout)


def race(branches, timeout=None) -> dict:
    return _parallel("race", branches, timeout)
