#!/usr/bin/env python3
"""Unit tests for scripts/release_telemetry_report.py (KOP-211)."""

from __future__ import annotations

import json
import sqlite3
import tempfile
import unittest
from pathlib import Path

import release_telemetry_report as rtr


class ReleaseTelemetryReportTest(unittest.TestCase):
    def _sample_turns(self) -> list[dict]:
        return [
            {
                "turn_id": "t-1",
                "scenario": "filesystem_count_only",
                "total_ms": 1000.0,
                "inference_ms": 500.0,
                "tool_ms": 100.0,
                "approval_wait_ms": 0.0,
                "framework_ms": 390.0,
            },
            {
                "turn_id": "t-2",
                "scenario": "simple_chat",
                "total_ms": 500.0,
                "inference_ms": 420.0,
                "tool_ms": 0.0,
                "approval_wait_ms": 0.0,
                "framework_ms": 75.0,
            },
        ]

    def test_deterministic_self_contained_html_and_no_baseline_notice(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            turns_path = tmp_dir / "turns.json"
            turns_path.write_text(json.dumps(self._sample_turns()), encoding="utf-8")
            out1 = tmp_dir / "r1.html"
            out2 = tmp_dir / "r2.html"
            sum1 = tmp_dir / "s1.json"

            rc1 = rtr.main(
                [
                    "--version", "v1.8.0",
                    "--commit", "abc1234",
                    "--turns-json", str(turns_path),
                    "--out", str(out1),
                    "--summary-out", str(sum1),
                ]
            )
            rc2 = rtr.main(
                [
                    "--version", "v1.8.0",
                    "--commit", "abc1234",
                    "--turns-json", str(turns_path),
                    "--out", str(out2),
                ]
            )
            self.assertEqual(rc1, 0)
            self.assertEqual(rc2, 0)
            html1 = out1.read_text(encoding="utf-8")
            html2 = out2.read_text(encoding="utf-8")
            self.assertEqual(html1, html2)
            # Self-contained: zero external URLs or CDN references.
            for forbidden in ("http://", "https://", "<link ", "<script src"):
                self.assertNotIn(forbidden, html1)
            self.assertIn("No comparable previous-release baseline was supplied", html1)
            self.assertIn("RECONCILED", html1)
            self.assertIn("filesystem_count_only", html1)

    def test_baseline_comparison_renders_signed_deltas(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            turns_path = tmp_dir / "turns.json"
            turns_path.write_text(json.dumps(self._sample_turns()), encoding="utf-8")
            base_path = tmp_dir / "baseline.json"
            base_summary = rtr.compute_summary("v1.7.0", "oldsha", rtr.normalize_turns(self._sample_turns()), None, 5.0)
            base_summary["percentiles"]["p95"]["framework_ms"] = 200.0
            base_path.write_text(json.dumps(base_summary), encoding="utf-8")
            out = tmp_dir / "cmp.html"

            rc = rtr.main(
                [
                    "--version", "v1.8.0",
                    "--commit", "newsha",
                    "--turns-json", str(turns_path),
                    "--baseline-json", str(base_path),
                    "--out", str(out),
                ]
            )
            self.assertEqual(rc, 0)
            body = out.read_text(encoding="utf-8")
            self.assertIn("Comparison vs previous release (v1.7.0, p95)", body)
            self.assertIn("+", body)

    def test_unreconciled_residual_fails_loudly(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            bad_turns = [
                {
                    "turn_id": "t-bad",
                    "total_ms": 1000.0,
                    "inference_ms": 400.0,
                    "tool_ms": 100.0,
                    "approval_wait_ms": 0.0,
                    "framework_ms": 100.0,
                    # residual = 400ms (40%)
                }
            ]
            turns_path = tmp_dir / "bad.json"
            turns_path.write_text(json.dumps(bad_turns), encoding="utf-8")
            out = tmp_dir / "bad.html"

            rc = rtr.main(
                [
                    "--version", "v1.8.0",
                    "--commit", "badsha",
                    "--turns-json", str(turns_path),
                    "--out", str(out),
                ]
            )
            self.assertEqual(rc, 2)
            self.assertIn("UNRECONCILED", out.read_text(encoding="utf-8"))

    def test_sqlite_ingestion_and_scorecard(self) -> None:
        with tempfile.TemporaryDirectory() as tmp:
            tmp_dir = Path(tmp)
            db_path = tmp_dir / "state.db"
            conn = sqlite3.connect(db_path)
            conn.execute(
                "CREATE TABLE turn_diagnostics (turn_id TEXT, total_ms REAL, inference_ms REAL, tool_ms REAL, approval_wait_ms REAL, framework_ms REAL)"
            )
            conn.execute(
                "INSERT INTO turn_diagnostics VALUES ('t-db-1', 1000, 700, 100, 0, 195)"
            )
            conn.commit()
            conn.close()

            sc_path = tmp_dir / "scorecard.json"
            sc_path.write_text(
                json.dumps(
                    {
                        "runners": [
                            {
                                "name": "battery",
                                "title": "Primary battery",
                                "passed": True,
                                "exit_code": 0,
                                "duration_s": 123.4,
                            }
                        ]
                    }
                ),
                encoding="utf-8",
            )
            out = tmp_dir / "db.html"
            rc = rtr.main(
                [
                    "--version", "v1.8.0",
                    "--commit", "dbsha",
                    "--db", str(db_path),
                    "--scorecard", str(sc_path),
                    "--out", str(out),
                ]
            )
            self.assertEqual(rc, 0)
            body = out.read_text(encoding="utf-8")
            self.assertIn("t-db-1", body)
            self.assertIn("battery", body)
            self.assertIn("123.4 s", body)


if __name__ == "__main__":
    unittest.main()
