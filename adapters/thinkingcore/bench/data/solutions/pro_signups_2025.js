show({ count: customers({ plan: "pro" }).filter((c) => c.signup_date.startsWith("2025")).length });
