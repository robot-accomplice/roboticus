#!/usr/bin/env python3
"""Regression guard for KOP-167: --label without --output-dir must resolve a valid report path."""

import importlib.util
import os
import pathlib
import unittest

REPO = pathlib.Path(__file__).resolve().parent.parent
SOAK_PATH = REPO / "scripts" / "run-agent-behavior-soak.py"


def _load_soak_module():
    spec = importlib.util.spec_from_file_location("run_agent_behavior_soak", SOAK_PATH)
    mod = importlib.util.module_from_spec(spec)
    assert spec and spec.loader
    spec.loader.exec_module(mod)
    return mod


class TestSoakCliLabel(unittest.TestCase):
    def test_label_without_output_dir_sets_report_path_under_failure_dir(self):
        mod = _load_soak_module()
        prev = os.environ.get("SOAK_REPORT_PATH")
        try:
            os.environ.pop("SOAK_REPORT_PATH", None)
            mod.apply_cli_overrides(["run-agent-behavior-soak.py", "--label", "my label!"])
            got = os.environ.get("SOAK_REPORT_PATH", "")
            self.assertTrue(got, "SOAK_REPORT_PATH must be populated when --label is passed")
            p = pathlib.Path(got)
            self.assertEqual(p.parent, pathlib.Path(mod.SOAK_FAILURE_DIR).expanduser())
            self.assertTrue(p.name.startswith("kopos-my-label-"), f"unexpected filename: {p.name}")
            self.assertTrue(p.name.endswith(".json"), f"expected .json suffix: {p.name}")
        finally:
            if prev is None:
                os.environ.pop("SOAK_REPORT_PATH", None)
            else:
                os.environ["SOAK_REPORT_PATH"] = prev


if __name__ == "__main__":
    unittest.main()
