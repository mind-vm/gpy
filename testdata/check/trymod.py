try:
    import no_such_module as np
except ImportError:
    np = None
print(np is None)
