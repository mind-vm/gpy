n = P["n"]
flows = [P["pay"] + (P["premium"] if k % 12 == 0 else 0) + (P["balloon"] if k == n else 0) for k in range(1, n + 1)]
i = 0.05
for _ in range(100):  # Newton
    f = sum(c * (1 + i) ** (-k / 12) for k, c in enumerate(flows, 1)) - P["net"]
    df = sum(-k / 12 * c * (1 + i) ** (-k / 12 - 1) for k, c in enumerate(flows, 1))
    i -= f / df
show(rate_bp=round(i * 10000), cost_cents=sum(flows) - P["net"])
