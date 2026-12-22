#!/usr/bin/env python3
"""Generate a self-contained local HTML telemetry report for the pre-release ceremony (KOP-211).

All CSS and SVG charts are inline with zero external network calls, CDNs, or fonts.
The output is deterministic for identical inputs so release artifacts can be diffed.
"""

from __future__ import annotations

import argparse
import html
import json
import math
import sqlite3
import subprocess
import sys
from pathlib import Path
from typing import Any


COMPONENTS = (
    ("inference_ms", "Inference", "#2563eb"),
    ("tool_ms", "Tool execution", "#0d9488"),
    ("approval_wait_ms", "Approval wait", "#d97706"),
    ("framework_ms", "Framework stages", "#7c3aed"),
    ("residual_ms", "Residual", "#dc2626"),
)


def percentile(values: list[float], p: float) -> float:
    if not values:
        return 0.0
    ordered = sorted(values)
    if len(ordered) == 1:
        return float(ordered[0])
    rank = (p / 100.0) * (len(ordered) - 1)
    lo = math.floor(rank)
    hi = math.ceil(rank)
    if lo == hi:
        return float(ordered[lo])
    frac = rank - lo
    return float(ordered[lo] + (ordered[hi] - ordered[lo]) * frac)


def load_turns_from_sqlite(db_path: Path) -> list[dict[str, Any]]:
    conn = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    conn.row_factory = sqlite3.Row
    try:
        cols = {
            row["name"]
            for row in conn.execute("PRAGMA table_info(turn_diagnostics)").fetchall()
        }
        if not cols:
            return []
        has_framework = "framework_ms" in cols
        has_approval = "approval_wait_ms" in cols
        has_tool = "tool_ms" in cols
        has_inference = "inference_ms" in cols
        has_total = "total_ms" in cols or "duration_ms" in cols
        total_col = "total_ms" if "total_ms" in cols else ("duration_ms" if "duration_ms" in cols else "0")
        inf_col = "inference_ms" if has_inference else "0"
        tool_col = "tool_ms" if has_tool else "0"
        appr_col = "approval_wait_ms" if has_approval else "0"
        fw_col = "framework_ms" if has_framework else "0"
        id_col = "turn_id" if "turn_id" in cols else "rowid"
        if not has_total:
            return []
        rows = conn.execute(
            f"SELECT {id_col} AS turn_id, "
            f"COALESCE({total_col}, 0) AS total_ms, "
            f"COALESCE({inf_col}, 0) AS inference_ms, "
            f"COALESCE({tool_col}, 0) AS tool_ms, "
            f"COALESCE({appr_col}, 0) AS approval_wait_ms, "
            f"COALESCE({fw_col}, 0) AS framework_ms "
            f"FROM turn_diagnostics ORDER BY {id_col} ASC"
        ).fetchall()
        out: list[dict[str, Any]] = []
        for r in rows:
            total = float(r["total_ms"])
            inf = float(r["inference_ms"])
            tool = float(r["tool_ms"])
            appr = float(r["approval_wait_ms"])
            fw = float(r["framework_ms"])
            residual = total - (inf + tool + appr + fw)
            out.append(
                {
                    "turn_id": str(r["turn_id"]),
                    "scenario": "",
                    "total_ms": total,
                    "inference_ms": inf,
                    "tool_ms": tool,
                    "approval_wait_ms": appr,
                    "framework_ms": fw,
                    "residual_ms": residual,
                }
            )
        return out
    finally:
        conn.close()


def normalize_turns(raw_turns: list[dict[str, Any]]) -> list[dict[str, Any]]:
    turns: list[dict[str, Any]] = []
    for i, item in enumerate(raw_turns):
        total = float(item.get("total_ms", 0.0))
        inf = float(item.get("inference_ms", 0.0))
        tool = float(item.get("tool_ms", 0.0))
        appr = float(item.get("approval_wait_ms", 0.0))
        fw = float(item.get("framework_ms", 0.0))
        if "residual_ms" in item:
            residual = float(item["residual_ms"])
        else:
            residual = total - (inf + tool + appr + fw)
        turns.append(
            {
                "turn_id": str(item.get("turn_id", f"turn-{i+1}")),
                "scenario": str(item.get("scenario", "")),
                "total_ms": total,
                "inference_ms": inf,
                "tool_ms": tool,
                "approval_wait_ms": appr,
                "framework_ms": fw,
                "residual_ms": residual,
            }
        )
    return turns


def compute_summary(
    version: str,
    commit: str,
    turns: list[dict[str, Any]],
    scorecard: dict[str, Any] | None,
    max_residual_pct: float,
) -> dict[str, Any]:
    percentiles: dict[str, dict[str, float]] = {}
    for p_label, p_val in (("p50", 50), ("p90", 90), ("p95", 95), ("p99", 99)):
        bucket: dict[str, float] = {
            "total_ms": round(percentile([t["total_ms"] for t in turns], p_val), 2)
        }
        for key, _, _ in COMPONENTS:
            bucket[key] = round(percentile([t[key] for t in turns], p_val), 2)
        percentiles[p_label] = bucket

    residual_shares = [
        (abs(t["residual_ms"]) / t["total_ms"] * 100.0) if t["total_ms"] > 0 else 0.0
        for t in turns
    ]
    p50_residual_pct = round(percentile(residual_shares, 50), 2)
    p95_residual_pct = round(percentile(residual_shares, 95), 2)
    reconciled = (len(turns) == 0) or (p95_residual_pct <= max_residual_pct)

    outliers = sorted(
        (
            {
                "turn_id": t["turn_id"],
                "scenario": t["scenario"],
                "framework_ms": round(t["framework_ms"], 1),
                "total_ms": round(t["total_ms"], 1),
                "framework_share_pct": round(
                    (t["framework_ms"] / t["total_ms"] * 100.0) if t["total_ms"] > 0 else 0.0,
                    2,
                ),
            }
            for t in turns
        ),
        key=lambda row: (-row["framework_share_pct"], -row["framework_ms"], row["turn_id"]),
    )[:10]

    runners = []
    soak_passed = True
    if scorecard and isinstance(scorecard.get("runners"), list):
        for r in scorecard["runners"]:
            passed = bool(r.get("passed", False))
            if not passed:
                soak_passed = False
            runners.append(
                {
                    "name": str(r.get("name", "")),
                    "title": str(r.get("title", "")),
                    "passed": passed,
                    "exit_code": int(r.get("exit_code", -1)),
                    "duration_s": round(float(r.get("duration_s", 0.0)), 1),
                }
            )

    return {
        "version": version,
        "commit": commit,
        "turn_count": len(turns),
        "percentiles": percentiles,
        "reconciliation": {
            "p50_residual_pct": p50_residual_pct,
            "p95_residual_pct": p95_residual_pct,
            "max_residual_pct": max_residual_pct,
            "reconciled": reconciled,
        },
        "framework_outliers": outliers,
        "soak": {
            "present": bool(runners),
            "passed": soak_passed if runners else None,
            "runners": runners,
        },
    }


def render_stacked_percentile_svg(percentiles: dict[str, dict[str, float]]) -> str:
    rows = ("p50", "p90", "p95", "p99")
    max_total = max(
        (
            sum(max(0.0, percentiles[r][k]) for k, _, _ in COMPONENTS)
            for r in rows
        ),
        default=1.0,
    )
    if max_total <= 0:
        max_total = 1.0
    width = 680
    left = 56
    bar_w = 520
    row_h = 32
    height = 24 + len(rows) * row_h + 28
    parts = [
        f'<svg viewBox="0 0 {width} {height}" width="100%" height="{height}" role="img" aria-label="Latency decomposition by percentile">'
    ]
    for idx, r in enumerate(rows):
        y = 14 + idx * row_h
        parts.append(
            f'<text x="8" y="{y + 16}" font-size="12" font-weight="600" fill="var(--text)">{r}</text>'
        )
        x = float(left)
        row_total = 0.0
        for key, label, color in COMPONENTS:
            val = max(0.0, percentiles[r][key])
            row_total += val
            w = (val / max_total) * bar_w
            if w >= 0.5:
                parts.append(
                    f'<rect x="{x:.1f}" y="{y + 3}" width="{w:.1f}" height="18" fill="{color}">'
                    f"<title>{html.escape(label)}: {val:.1f} ms</title></rect>"
                )
            x += w
        parts.append(
            f'<text x="{left + bar_w + 10}" y="{y + 16}" font-size="11" fill="var(--muted)">{row_total:.1f} ms</text>'
        )
    # Legend
    ly = height - 10
    lx = left
    for _, label, color in COMPONENTS:
        parts.append(f'<rect x="{lx}" y="{ly - 9}" width="10" height="10" fill="{color}" />')
        parts.append(
            f'<text x="{lx + 14}" y="{ly}" font-size="11" fill="var(--muted)">{html.escape(label)}</text>'
        )
        lx += 112
    parts.append("</svg>")
    return "\n".join(parts)


def render_baseline_section(
    summary: dict[str, Any], baseline: dict[str, Any] | None
) -> str:
    if not baseline or not isinstance(baseline.get("percentiles"), dict):
        return (
            '<section class="panel">'
            "<h2>Comparison vs previous release</h2>"
            '<p class="muted">No comparable previous-release baseline was supplied. '
            "Pass <code>--baseline-json</code> with the prior tag's summary JSON to render signed deltas.</p>"
            "</section>"
        )
    base_ver = html.escape(str(baseline.get("version", "previous")))
    base_p95 = baseline["percentiles"].get("p95", {})
    cur_p95 = summary["percentiles"]["p95"]
    rows_html = []
    for key, label, _ in (("total_ms", "Total turn", ""), *COMPONENTS):
        b = float(base_p95.get(key, 0.0))
        c = float(cur_p95.get(key, 0.0))
        delta = c - b
        sign = "+" if delta > 0 else ""
        cls = "delta-worse" if delta > 0 else ("delta-better" if delta < 0 else "muted")
        rows_html.append(
            f"<tr><td>{html.escape(label)}</td>"
            f'<td class="num">{b:.1f} ms</td>'
            f'<td class="num">{c:.1f} ms</td>'
            f'<td class="num {cls}">{sign}{delta:.1f} ms</td></tr>'
        )
    return (
        '<section class="panel">'
        f"<h2>Comparison vs previous release ({base_ver}, p95)</h2>"
        "<table><thead><tr><th>Component</th><th class=\"num\">Previous</th>"
        '<th class="num">Current</th><th class="num">Delta</th></tr></thead>'
        f"<tbody>{''.join(rows_html)}</tbody></table></section>"
    )


def render_html(summary: dict[str, Any], baseline: dict[str, Any] | None) -> str:
    rec = summary["reconciliation"]
    rec_status = "RECONCILED" if rec["reconciled"] else "UNRECONCILED"
    rec_cls = "badge-ok" if rec["reconciled"] else "badge-fail"

    pct_rows = []
    for p_label in ("p50", "p90", "p95", "p99"):
        b = summary["percentiles"][p_label]
        pct_rows.append(
            f"<tr><td><strong>{p_label}</strong></td>"
            f'<td class="num">{b["total_ms"]:.1f}</td>'
            f'<td class="num">{b["inference_ms"]:.1f}</td>'
            f'<td class="num">{b["tool_ms"]:.1f}</td>'
            f'<td class="num">{b["approval_wait_ms"]:.1f}</td>'
            f'<td class="num">{b["framework_ms"]:.1f}</td>'
            f'<td class="num">{b["residual_ms"]:.1f}</td></tr>'
        )

    outlier_rows = []
    for o in summary["framework_outliers"]:
        outlier_rows.append(
            f"<tr><td><code>{html.escape(o['turn_id'])}</code></td>"
            f"<td>{html.escape(o['scenario'] or '-')}</td>"
            f'<td class="num">{o["framework_ms"]:.1f} ms</td>'
            f'<td class="num">{o["total_ms"]:.1f} ms</td>'
            f'<td class="num">{o["framework_share_pct"]:.1f}%</td></tr>'
        )
    if not outlier_rows:
        outlier_rows.append('<tr><td colspan="5" class="muted">No turn telemetry rows recorded.</td></tr>')

    soak = summary["soak"]
    if soak["present"]:
        soak_rows = []
        for r in soak["runners"]:
            st = "PASS" if r["passed"] else "FAIL"
            cls = "badge-ok" if r["passed"] else "badge-fail"
            soak_rows.append(
                f"<tr><td><code>{html.escape(r['name'])}</code></td>"
                f'<td><span class="badge {cls}">{st}</span></td>'
                f'<td class="num">{r["duration_s"]:.1f} s</td>'
                f'<td class="num">{r["exit_code"]}</td>'
                f"<td>{html.escape(r['title'])}</td></tr>"
            )
        soak_section = (
            '<section class="panel"><h2>Soak scorecard</h2>'
            '<table><thead><tr><th>Runner</th><th>Status</th><th class="num">Duration</th>'
            '<th class="num">Exit</th><th>Scope</th></tr></thead>'
            f"<tbody>{''.join(soak_rows)}</tbody></table></section>"
        )
    else:
        soak_section = (
            '<section class="panel"><h2>Soak scorecard</h2>'
            '<p class="muted">No soak scorecard JSON supplied.</p></section>'
        )

    return f"""<!DOCTYPE html>
<html lang="en">
<head>
<meta charset="utf-8">
<title>Release Telemetry Report — {html.escape(summary['version'])}</title>
<style>
:root {{
  --bg: #f8fafc;
  --surface: #ffffff;
  --border: #cbd5e1;
  --text: #0f172a;
  --muted: #475569;
  --ok-bg: #dcfce7;
  --ok-fg: #166534;
  --fail-bg: #fee2e2;
  --fail-fg: #991b1b;
}}
* {{ box-sizing: border-box; }}
body {{
  margin: 0;
  padding: 24px;
  font-family: -apple-system, BlinkMacSystemFont, "Segoe UI", sans-serif;
  background: var(--bg);
  color: var(--text);
  line-height: 1.45;
}}
.wrap {{ max-width: 960px; margin: 0 auto; }}
header {{
  display: flex;
  justify-content: space-between;
  align-items: baseline;
  border-bottom: 1px solid var(--border);
  padding-bottom: 12px;
  margin-bottom: 20px;
}}
h1 {{ margin: 0; font-size: 20px; }}
h2 {{ margin: 0 0 12px 0; font-size: 15px; }}
.meta {{ color: var(--muted); font-size: 13px; }}
.panel {{
  background: var(--surface);
  border: 1px solid var(--border);
  padding: 16px;
  margin-bottom: 16px;
}}
table {{ width: 100%; border-collapse: collapse; font-size: 13px; }}
th, td {{ padding: 6px 8px; border-bottom: 1px solid var(--border); text-align: left; }}
th {{ color: var(--muted); font-weight: 600; }}
.num {{ text-align: right; font-variant-numeric: tabular-nums; }}
.muted {{ color: var(--muted); }}
.badge {{
  display: inline-block;
  padding: 2px 8px;
  font-size: 12px;
  font-weight: 600;
  border: 1px solid transparent;
}}
.badge-ok {{ background: var(--ok-bg); color: var(--ok-fg); }}
.badge-fail {{ background: var(--fail-bg); color: var(--fail-fg); }}
.delta-worse {{ color: var(--fail-fg); font-weight: 600; }}
.delta-better {{ color: var(--ok-fg); font-weight: 600; }}
code {{ font-family: ui-monospace, SFMono-Regular, Menlo, monospace; font-size: 12px; }}
</style>
</head>
<body>
<div class="wrap">
  <header>
    <div>
      <h1>Kopos Release Telemetry — {html.escape(summary['version'])}</h1>
      <div class="meta">Commit <code>{html.escape(summary['commit'])}</code> · Turns measured: {summary['turn_count']}</div>
    </div>
    <div><span class="badge {rec_cls}">{rec_status}</span></div>
  </header>

  <section class="panel">
    <h2>Residual reconciliation</h2>
    <p>p50 residual: <strong>{rec['p50_residual_pct']:.2f}%</strong> · p95 residual: <strong>{rec['p95_residual_pct']:.2f}%</strong> (threshold &le; {rec['max_residual_pct']:.2f}%)</p>
  </section>

  <section class="panel">
    <h2>Latency decomposition by percentile (ms)</h2>
    {render_stacked_percentile_svg(summary['percentiles'])}
    <table>
      <thead>
        <tr>
          <th>Percentile</th>
          <th class="num">Total</th>
          <th class="num">Inference</th>
          <th class="num">Tools</th>
          <th class="num">Approval wait</th>
          <th class="num">Framework</th>
          <th class="num">Residual</th>
        </tr>
      </thead>
      <tbody>{''.join(pct_rows)}</tbody>
    </table>
  </section>

  {render_baseline_section(summary, baseline)}

  <section class="panel">
    <h2>Framework-share outliers (top 10)</h2>
    <table>
      <thead>
        <tr>
          <th>Turn</th>
          <th>Scenario</th>
          <th class="num">Framework</th>
          <th class="num">Total</th>
          <th class="num">Framework share</th>
        </tr>
      </thead>
      <tbody>{''.join(outlier_rows)}</tbody>
    </table>
  </section>

  {soak_section}
</div>
</body>
</html>
"""


def default_commit() -> str:
    try:
        return subprocess.check_output(
            ["git", "rev-parse", "--short", "HEAD"], text=True
        ).strip()
    except Exception:
        return "unknown"


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Emit self-contained release telemetry HTML report (KOP-211).")
    ap.add_argument("--version", required=True, help="Release version label (e.g. v1.8.0)")
    ap.add_argument("--commit", default="", help="Git commit SHA (defaults to git HEAD)")
    ap.add_argument("--db", type=Path, help="SQLite state.db with turn_diagnostics")
    ap.add_argument("--turns-json", type=Path, help="JSON list of turn latency decomposition objects")
    ap.add_argument("--baseline-json", type=Path, help="Previous release summary JSON for comparison")
    ap.add_argument("--scorecard", type=Path, help="Soak suite scorecard JSON")
    ap.add_argument("--out", type=Path, required=True, help="Output path for self-contained HTML report")
    ap.add_argument("--summary-out", type=Path, help="Optional path to write machine-readable summary JSON")
    ap.add_argument("--max-residual-pct", type=float, default=5.0, help="Maximum allowed p95 residual share (percent)")
    ap.add_argument("--allow-unreconciled", action="store_true", help="Exit 0 even when residual exceeds threshold")
    args = ap.parse_args(argv)

    commit = args.commit.strip() or default_commit()
    turns: list[dict[str, Any]] = []
    if args.db:
        turns.extend(load_turns_from_sqlite(args.db))
    if args.turns_json:
        turns.extend(normalize_turns(json.loads(args.turns_json.read_text(encoding="utf-8"))))

    scorecard = json.loads(args.scorecard.read_text(encoding="utf-8")) if args.scorecard else None
    baseline = json.loads(args.baseline_json.read_text(encoding="utf-8")) if args.baseline_json else None

    summary = compute_summary(args.version, commit, turns, scorecard, args.max_residual_pct)
    html_text = render_html(summary, baseline)

    args.out.parent.mkdir(parents=True, exist_ok=True)
    args.out.write_text(html_text, encoding="utf-8")
    if args.summary_out:
        args.summary_out.parent.mkdir(parents=True, exist_ok=True)
        args.summary_out.write_text(json.dumps(summary, indent=2, sort_keys=True) + "\n", encoding="utf-8")

    if not summary["reconciliation"]["reconciled"] and not args.allow_unreconciled:
        print(
            f"FAIL: p95 residual {summary['reconciliation']['p95_residual_pct']:.2f}% exceeds "
            f"threshold {args.max_residual_pct:.2f}% (report written to {args.out})",
            file=sys.stderr,
        )
        return 2
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
