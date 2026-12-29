# Tests for category-aware soak latency budgets (KOP-192).
# Run: python3 scripts/test_soak_category_latency.py
import importlib.util
import pathlib
import sys

_spec = importlib.util.spec_from_file_location(
    "bsoak", pathlib.Path(__file__).resolve().parent / "run-agent-behavior-soak.py"
)
mod = importlib.util.module_from_spec(_spec)
sys.modules["bsoak"] = mod
try:
    _spec.loader.exec_module(mod)
except SystemExit:
    pass

_failures = []


def check(label, cond):
    print(("  [ok  ] " if cond else "  [FAIL] ") + label)
    if not cond:
        _failures.append(label)


# 1. Same-provider control pair: kimi-k3 (reasoning) vs kimi-k2.7-code (standard)
cat_k3, mult_k3 = mod.resolve_model_category("moonshot/kimi-k3")
cat_k27, mult_k27 = mod.resolve_model_category("moonshot/kimi-k2.7-code")
check("kimi-k3 resolves to reasoning category", cat_k3 == "reasoning" and mult_k3 == 3.0)
check("kimi-k2.7-code resolves to standard category", cat_k27 == "standard" and mult_k27 == 1.0)

# 2. Undeclared model fails loud when require_declared=True, reports undeclared otherwise
cat_unk, mult_unk = mod.resolve_model_category("vendor/unknown-model-x", require_declared=False)
check("undeclared model reports undeclared with 1.0 multiplier", cat_unk == "undeclared" and mult_unk == 1.0)

raised = False
try:
    mod.resolve_model_category("vendor/unknown-model-x", require_declared=True)
except ValueError:
    raised = True
check("undeclared model fails loud when require_declared=True", raised)

# 3. Same 275s turn against 240s base budget: passes for reasoning, fails for standard
chk = mod.check_latency_with_limit(240.0)
ok_k3, msg_k3 = chk({"_latency_s": 275.0, "model": "moonshot/kimi-k3"}, "")
ok_k27, msg_k27 = chk({"_latency_s": 275.0, "model": "moonshot/kimi-k2.7-code"}, "")
check("reasoning model 275s passes 240s base budget (3x -> 720s)", ok_k3)
check("verdict names model_category=reasoning", "model_category=reasoning" in msg_k3)
check("standard model 275s fails 240s base budget", not ok_k27)
check("verdict names model_category=standard", "model_category=standard" in msg_k27)

# 4. Reasoning time deducted from answer latency when reported
ok_deduct, msg_deduct = chk(
    {"_latency_s": 275.0, "_reasoning_latency_ms": 150000, "_reasoning_tokens": 4200, "model": "vendor/unknown"},
    "",
)
check("reported reasoning_ms deducted from answer latency passes 240s", ok_deduct)
check("verdict surfaces reasoning_ms and reasoning_tokens", "reasoning_ms=150000" in msg_deduct and "reasoning_tokens=4200" in msg_deduct)

# 5. latency_breakdown_from_diagnostics records reasoning metrics separately
bd = mod.latency_breakdown_from_diagnostics(
    {"total_ms": 200000},
    [
        {
            "event_type": "model_attempt_finished",
            "duration_ms": 190000,
            "details": {"latency_ms": 190000, "reasoning_ms": 140000, "reasoning_tokens": 3500},
        }
    ],
)
check("breakdown captures reasoning_latency_ms", bd["reasoning_latency_ms"] == 140000)
check("breakdown captures reasoning_tokens", bd["reasoning_tokens"] == 3500)
check("breakdown preserves framework_latency_ms", bd["framework_latency_ms"] == 10000)

if _failures:
    print(f"\nFAILED ({len(_failures)}): {_failures}")
    sys.exit(1)
print("\nALL PASSED")
