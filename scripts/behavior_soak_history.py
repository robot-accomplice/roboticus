#!/usr/bin/env python3
"""Maintain release-over-release behavior soak trend history.

The history is derived from retained behavior soak reports. It intentionally
stores route/tier and latency attribution so local-model latency does not get
misread as framework regression.
"""

from __future__ import annotations

import argparse
import json
import math
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional


SCHEMA_VERSION = 1
LOCAL_PROVIDERS = {"ollama", "llama-cpp", "docker-model-runner", "vllm"}
CLOUD_PROVIDERS = {
    "anthropic",
    "deepseek",
    "google",
    "moonshot",
    "openai",
    "openrouter",
    "venice",
}


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("reports", nargs="+", type=Path, help="behavior soak report JSON files")
    parser.add_argument("--release", required=True, help="release label, for example 1.1.0")
    parser.add_argument("--out", required=True, type=Path, help="history JSON path to update")
    args = parser.parse_args()

    history = load_history(args.out)
    existing = {run.get("report_path"): run for run in history["runs"]}
    for report_path in args.reports:
        run = summarize_report(args.release, report_path)
        existing[run["report_path"]] = run

    history["runs"] = sorted(existing.values(), key=lambda run: (run.get("generated_at") or "", run.get("report_path") or ""))
    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(json.dumps(history, indent=2, sort_keys=True) + "\n")
    print(f"updated {args.out} with {len(args.reports)} report(s)")
    return 0


def load_history(path: Path) -> Dict[str, Any]:
    if not path.exists():
        return {"schema_version": SCHEMA_VERSION, "runs": []}
    data = json.loads(path.read_text())
    if not isinstance(data, dict):
        raise ValueError(f"{path} must contain a JSON object")
    data.setdefault("schema_version", SCHEMA_VERSION)
    data.setdefault("runs", [])
    return data


def summarize_report(release: str, report_path: Path) -> Dict[str, Any]:
    report = json.loads(report_path.read_text())
    rows = [row for row in report.get("results") or [] if isinstance(row, dict)]
    log_monitor = report.get("log_monitor") if isinstance(report.get("log_monitor"), dict) else {}
    log_counts = log_monitor.get("counts_by_category") if isinstance(log_monitor.get("counts_by_category"), dict) else {}
    route = route_label(report, rows)

    return {
        "release": release,
        "label": label_for(report_path),
        "report_path": str(report_path),
        "generated_at": report.get("generated_at"),
        "git_commit": report.get("git_commit"),
        "git_dirty": bool(report.get("git_dirty")),
        "total": int(report.get("total") or len(rows)),
        "passed": int(report.get("passed") or count_rows(rows, True)),
        "failed": int(report.get("failed") or count_rows(rows, False)),
        "model_route": route,
        "model_tier": model_tier(report, rows),
        "final_models": sorted(set(compact(row.get("final_model")) for row in rows if compact(row.get("final_model")))),
        "final_providers": sorted(set(compact(row.get("final_provider")) for row in rows if compact(row.get("final_provider")))),
        "retry_model_call_waits": int(log_counts.get("retry_model_call_wait") or 0),
        "multi_step_model_call_waits": int(log_counts.get("multi_step_model_call_wait") or 0),
        "release_gate_findings": int(log_monitor.get("release_gate_findings") or 0),
        "stress_only_findings": int(log_monitor.get("stress_only_findings") or 0),
        "attribution_only_findings": int(log_monitor.get("attribution_only_findings") or 0),
        "avg_aggregate_latency_ms": average(row.get("aggregate_latency_ms") for row in rows),
        "p95_aggregate_latency_ms": percentile(row.get("aggregate_latency_ms") for row in rows),
        "avg_model_latency_ms": average(row.get("model_latency_ms") for row in rows),
        "p95_model_latency_ms": percentile(row.get("model_latency_ms") for row in rows),
        "avg_framework_latency_ms": average(row.get("framework_latency_ms") for row in rows),
        "p95_framework_latency_ms": percentile(row.get("framework_latency_ms") for row in rows),
        "avg_tool_latency_ms": average(row.get("tool_execution_total_ms") for row in rows),
        "avg_guard_retries": average(row.get("guard_retry_count") for row in rows),
        "avg_verifier_retries": average(row.get("verifier_retry_count") for row in rows),
        "avg_model_attempt_count": average(row.get("model_attempt_count") for row in rows),
        "avg_model_attempt_errors": average(row.get("model_attempt_error_count") for row in rows),
        "primary_latency_contributors": counts(row.get("primary_latency_contributor") for row in rows),
        "max_host_load1_per_cpu": max_number(resource_values(rows, "max_load1_per_cpu")),
        "min_memory_available_pct": min_number(resource_values(rows, "min_memory_available_pct")),
        "max_local_model_process_cpu_pct": max_number(resource_values(rows, "max_local_model_process_cpu_pct")),
    }


def label_for(path: Path) -> str:
    name = path.name
    return name[:-5] if name.endswith(".json") else name


def route_label(report: Dict[str, Any], rows: List[Dict[str, Any]]) -> str:
    routes = sorted(set(provider_model(row.get("final_provider"), row.get("final_model")) for row in rows))
    routes = [route for route in routes if route]
    if len(routes) == 1:
        return routes[0]
    models_seen = [compact(model) for model in report.get("models_seen") or [] if compact(model)]
    non_runtime = [model for model in models_seen if not model.startswith("runtime/")]
    if len(non_runtime) == 1:
        return non_runtime[0]
    if len(routes) > 1:
        return "mixed"
    return "unknown"


def model_tier(report: Dict[str, Any], rows: List[Dict[str, Any]]) -> str:
    tiers = set()
    for row in rows:
        for attempt in model_attempts(row):
            provider = compact(attempt.get("provider")).lower()
            model = compact(attempt.get("model")).lower()
            if attempt.get("is_local") is True or provider in LOCAL_PROVIDERS or model.startswith("ollama/"):
                tiers.add("local")
            elif provider in CLOUD_PROVIDERS:
                tiers.add("cloud")
    for row in rows:
        provider = compact(row.get("final_provider")).lower()
        model = compact(row.get("final_model")).lower()
        if provider in LOCAL_PROVIDERS or model.startswith("ollama/"):
            tiers.add("local")
        elif provider in CLOUD_PROVIDERS:
            tiers.add("cloud")
    if not tiers:
        models_seen = [compact(model).lower() for model in report.get("models_seen") or [] if compact(model)]
        non_runtime = [model for model in models_seen if not model.startswith("runtime/")]
        if not non_runtime:
            return "runtime"
        if all(model.startswith("ollama/") for model in non_runtime):
            return "local"
        if any(model.startswith("ollama/") for model in non_runtime):
            return "mixed"
        return "cloud"
    if len(tiers) == 1:
        return next(iter(tiers))
    return "mixed"


def model_attempts(row: Dict[str, Any]) -> Iterable[Dict[str, Any]]:
    breakdown = row.get("latency_breakdown") if isinstance(row.get("latency_breakdown"), dict) else {}
    attempts = breakdown.get("model_attempts")
    if isinstance(attempts, list):
        for attempt in attempts:
            if isinstance(attempt, dict):
                yield attempt


def provider_model(provider: Any, model: Any) -> str:
    provider_text = compact(provider)
    model_text = compact(model)
    if provider_text and model_text:
        return f"{provider_text}/{model_text}" if not model_text.startswith(provider_text + "/") else model_text
    return model_text or ""


def resource_values(rows: List[Dict[str, Any]], key: str) -> List[float]:
    values = []
    for row in rows:
        resource = row.get("resource_contention")
        if isinstance(resource, dict):
            value = number(resource.get(key))
            if value is not None:
                values.append(value)
    return values


def count_rows(rows: List[Dict[str, Any]], passed: bool) -> int:
    return sum(1 for row in rows if row.get("passed") is passed)


def counts(values: Iterable[Any]) -> Dict[str, int]:
    result: Dict[str, int] = {}
    for value in values:
        text = compact(value)
        if text:
            result[text] = result.get(text, 0) + 1
    return dict(sorted(result.items()))


def average(values: Iterable[Any]) -> Optional[float]:
    numbers = [value for value in (number(value) for value in values) if value is not None]
    if not numbers:
        return None
    return round(sum(numbers) / len(numbers), 3)


def percentile(values: Iterable[Any], pct: float = 95.0) -> Optional[float]:
    numbers = sorted(value for value in (number(value) for value in values) if value is not None)
    if not numbers:
        return None
    if len(numbers) == 1:
        return round(numbers[0], 3)
    rank = (pct / 100.0) * (len(numbers) - 1)
    low = math.floor(rank)
    high = math.ceil(rank)
    if low == high:
        return round(numbers[int(rank)], 3)
    return round(numbers[low] + (numbers[high] - numbers[low]) * (rank - low), 3)


def max_number(values: Iterable[Any]) -> Optional[float]:
    numbers = [value for value in (number(value) for value in values) if value is not None]
    return round(max(numbers), 3) if numbers else None


def min_number(values: Iterable[Any]) -> Optional[float]:
    numbers = [value for value in (number(value) for value in values) if value is not None]
    return round(min(numbers), 3) if numbers else None


def number(value: Any) -> Optional[float]:
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        return float(value)
    return None


def compact(value: Any) -> str:
    return str(value).strip() if value is not None else ""


if __name__ == "__main__":
    raise SystemExit(main())
