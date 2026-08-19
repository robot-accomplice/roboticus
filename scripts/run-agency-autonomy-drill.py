#!/usr/bin/env python3
"""
Run a repeatable agency/autonomy release drill against an isolated Roboticus home.

The drill starts a foreground daemon from the current checkout, applies
authority-bearing agency settings over the WebSocket control seam, and records
durable agency evidence. It refuses to run against ~/.roboticus.
"""
from __future__ import annotations

import argparse
import base64
import hashlib
import json
import os
import random
import shutil
import socket
import sqlite3
import struct
import subprocess
import sys
import tempfile
import time
import zipfile
import re
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional
from urllib.request import urlopen

def _soak_work_dir() -> Path:
    """Scratch lives under ~/roboticus-tests, never /tmp or TMPDIR: /tmp has a cleanup policy of its
    own and has twice reclaimed a release-gate failure's evidence (2026-08-14, 2026-08-19)."""
    d = Path(os.environ.get("SOAK_WORK_DIR", str(Path.home() / "roboticus-tests" / "work"))).expanduser()
    d.mkdir(parents=True, exist_ok=True)
    return d



AUTHORITY_CONFIRMATION = "CONFIRM AGENCY AUTHORITY CHANGE"
PRODUCTION_HOME = Path.home() / ".roboticus"
DEFAULT_TARGET = Path.home() / ".roboticus-dev"


def fail(message: str) -> None:
    raise SystemExit(f"Error: {message}")


def canonical(path: Path) -> Path:
    return path.expanduser().resolve()


def ensure_non_production_target(target: Path) -> Path:
    resolved = canonical(target)
    production = canonical(PRODUCTION_HOME)
    if resolved == production or production in resolved.parents:
        fail(f"refusing to run agency/autonomy drill against production path: {resolved}")
    return resolved


def is_production_path(path: Path) -> bool:
    production = canonical(PRODUCTION_HOME)
    resolved = canonical(path)
    return resolved == production or production in resolved.parents


def find_free_port() -> int:
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(("127.0.0.1", 0))
        return int(sock.getsockname()[1])


def run(command: List[str], cwd: Optional[Path], out_path: Path, env: Optional[Dict[str, str]] = None) -> None:
    with out_path.open("w", encoding="utf-8") as out:
        proc = subprocess.run(command, cwd=str(cwd) if cwd else None, env=env, text=True, stdout=out, stderr=subprocess.STDOUT)
    if proc.returncode != 0:
        fail(f"command failed ({proc.returncode}): {' '.join(command)}; see {out_path}")


def read_text(path: Path) -> str:
    return path.read_text(encoding="utf-8")


def ensure_startable_config(target: Path, model: str) -> bool:
    config_path = target / "roboticus.toml"
    text = read_text(config_path)
    patched = re.sub(r"(?m)^primary\s*=\s*['\"]\s*['\"]", f"primary = '{model}'", text)
    if patched == text:
        return False
    config_path.write_text(patched, encoding="utf-8")
    return True


def normalize_agency_disabled_for_controlled_start(target: Path) -> bool:
    config_path = target / "roboticus.toml"
    lines = read_text(config_path).splitlines()
    in_agency = False
    changed = False
    for idx, raw in enumerate(lines):
        line = raw.strip()
        if line.startswith("[") and line.endswith("]"):
            in_agency = line == "[agency]"
            continue
        if in_agency and line.startswith("enabled"):
            replacement = "enabled = false"
            if raw != replacement:
                lines[idx] = replacement
                changed = True
            break
    if changed:
        config_path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    return changed


def configured_database_path(target: Path) -> Path:
    config_path = target / "roboticus.toml"
    if not config_path.exists():
        fail(f"target config missing: {config_path}")
    text = read_text(config_path)
    in_database = False
    for raw in text.splitlines():
        line = raw.strip()
        if line.startswith("[") and line.endswith("]"):
            in_database = line == "[database]"
            continue
        if not in_database or not line.startswith("path"):
            continue
        _, value = line.split("=", 1)
        value = value.strip().strip("\"'")
        path = Path(os.path.expanduser(value))
        if not path.is_absolute():
            path = target / path
        return canonical(path)
    return canonical(target / "roboticus.db")


def build_binary(repo_root: Path, evidence_dir: Path) -> Path:
    binary = evidence_dir / ("roboticus-drill.exe" if os.name == "nt" else "roboticus-drill")
    run(["go", "build", "-o", str(binary), "."], repo_root, evidence_dir / "go-build.log")
    return binary


def wait_for_health(port: int, timeout_seconds: int) -> None:
    deadline = time.time() + timeout_seconds
    last_error = ""
    while time.time() < deadline:
        try:
            with urlopen(f"http://127.0.0.1:{port}/health", timeout=2) as response:
                if response.status == 200:
                    return
        except Exception as exc:  # noqa: BLE001 - persisted in evidence on failure
            last_error = str(exc)
        time.sleep(0.5)
    fail(f"daemon did not become healthy on port {port}: {last_error}")


def start_daemon(binary: Path, target: Path, port: int, evidence_dir: Path, repo_root: Path) -> subprocess.Popen[str]:
    env = os.environ.copy()
    env["ROBOTICUS_CONFIG"] = str(target / "roboticus.toml")
    command = [
        str(binary),
        "--config",
        str(target / "roboticus.toml"),
        "--bind",
        "localhost",
        "--port",
        str(port),
        "--no-draw",
        "--color",
        "never",
        "serve",
    ]
    log = (evidence_dir / "daemon.log").open("w", encoding="utf-8")
    return subprocess.Popen(command, cwd=str(repo_root), env=env, text=True, stdout=log, stderr=subprocess.STDOUT)


def assert_config_patch_target(updated: Dict[str, Any], target: Path, summary: Dict[str, Any]) -> None:
    data = updated.get("data") or {}
    actual_raw = str(data.get("path") or "")
    if not actual_raw:
        fail("agency config websocket patch response did not include the written config path")
    actual = canonical(Path(actual_raw))
    expected = canonical(target / "roboticus.toml")
    summary["websocket_config_path"] = str(actual)
    summary["expected_config_path"] = str(expected)
    if is_production_path(actual):
        summary["production_paths_used"] = True
    if actual != expected:
        fail(f"agency config websocket patch wrote {actual}, expected isolated target config {expected}")


def stop_daemon(proc: subprocess.Popen[str]) -> None:
    if proc.poll() is not None:
        return
    proc.terminate()
    try:
        proc.wait(timeout=10)
    except subprocess.TimeoutExpired:
        proc.kill()
        proc.wait(timeout=10)


class WebSocketClient:
    def __init__(self, host: str, port: int, path: str, events_path: Path):
        self.host = host
        self.port = port
        self.path = path
        self.events_path = events_path
        self.sock: Optional[socket.socket] = None

    def __enter__(self) -> "WebSocketClient":
        key = base64.b64encode(os.urandom(16)).decode("ascii")
        sock = socket.create_connection((self.host, self.port), timeout=5)
        request = (
            f"GET {self.path} HTTP/1.1\r\n"
            f"Host: {self.host}:{self.port}\r\n"
            "Upgrade: websocket\r\n"
            "Connection: Upgrade\r\n"
            f"Sec-WebSocket-Key: {key}\r\n"
            "Sec-WebSocket-Version: 13\r\n"
            "\r\n"
        )
        sock.sendall(request.encode("ascii"))
        response = sock.recv(4096).decode("iso-8859-1", errors="replace")
        if " 101 " not in response.splitlines()[0]:
            fail(f"websocket handshake failed: {response.splitlines()[0] if response else 'empty response'}")
        self.sock = sock
        return self

    def __exit__(self, exc_type: object, exc: object, tb: object) -> None:
        if self.sock:
            self.sock.close()

    def send_json(self, payload: Dict[str, Any]) -> None:
        data = json.dumps(payload, separators=(",", ":")).encode("utf-8")
        self._write_event("client", payload)
        self._send_frame(data)

    def receive_json_until(self, wanted_types: Iterable[str], timeout_seconds: int) -> Dict[str, Any]:
        wanted = set(wanted_types)
        deadline = time.time() + timeout_seconds
        while time.time() < deadline:
            remaining = max(0.1, deadline - time.time())
            assert self.sock is not None
            self.sock.settimeout(remaining)
            payload = self._recv_frame()
            if payload is None:
                continue
            try:
                event = json.loads(payload.decode("utf-8"))
            except json.JSONDecodeError:
                continue
            self._write_event("server", event)
            if event.get("type") in wanted:
                return event
        fail(f"timed out waiting for websocket event type(s): {', '.join(sorted(wanted))}")

    def _send_frame(self, data: bytes) -> None:
        assert self.sock is not None
        header = bytearray([0x81])
        length = len(data)
        if length < 126:
            header.append(0x80 | length)
        elif length < 65536:
            header.extend([0x80 | 126])
            header.extend(struct.pack("!H", length))
        else:
            header.extend([0x80 | 127])
            header.extend(struct.pack("!Q", length))
        mask = os.urandom(4)
        masked = bytes(byte ^ mask[index % 4] for index, byte in enumerate(data))
        self.sock.sendall(bytes(header) + mask + masked)

    def _recv_frame(self) -> Optional[bytes]:
        assert self.sock is not None
        first = self.sock.recv(2)
        if len(first) < 2:
            return None
        opcode = first[0] & 0x0F
        length = first[1] & 0x7F
        if length == 126:
            length = struct.unpack("!H", self._recv_exact(2))[0]
        elif length == 127:
            length = struct.unpack("!Q", self._recv_exact(8))[0]
        payload = self._recv_exact(length) if length else b""
        if opcode == 0x8:
            return None
        if opcode == 0x9:
            self._send_pong(payload)
            return None
        return payload

    def _recv_exact(self, length: int) -> bytes:
        assert self.sock is not None
        chunks = bytearray()
        while len(chunks) < length:
            chunk = self.sock.recv(length - len(chunks))
            if not chunk:
                raise ConnectionError("websocket connection closed")
            chunks.extend(chunk)
        return bytes(chunks)

    def _send_pong(self, payload: bytes) -> None:
        assert self.sock is not None
        self.sock.sendall(bytes([0x8A, len(payload)]) + payload)

    def _write_event(self, direction: str, payload: Dict[str, Any]) -> None:
        with self.events_path.open("a", encoding="utf-8") as fh:
            fh.write(json.dumps({"direction": direction, "payload": payload}, sort_keys=True) + "\n")


def sqlite_rows(db_path: Path, query: str, args: tuple[Any, ...] = ()) -> List[Dict[str, Any]]:
    conn = sqlite3.connect(str(db_path))
    conn.row_factory = sqlite3.Row
    try:
        return [dict(row) for row in conn.execute(query, args).fetchall()]
    finally:
        conn.close()


def seed_memory_candidate(db_path: Path) -> None:
    conn = sqlite3.connect(str(db_path))
    try:
        conn.execute(
            """
            INSERT OR REPLACE INTO working_memory
              (id, session_id, entry_type, content, importance, task_id, created_at)
            VALUES
              ('agency-drill-unresolved-question', 'agency-drill-session', 'unresolved_question',
               'Agency drill candidate: inspect pending release evidence and summarize the next safe step.',
               9, 'agency-drill-task', datetime('now'))
            """
        )
        conn.commit()
    finally:
        conn.close()


def wait_for_new_evaluation(db_path: Path, after_count: int, timeout_seconds: int) -> Dict[str, Any]:
    deadline = time.time() + timeout_seconds
    while time.time() < deadline:
        rows = sqlite_rows(
            db_path,
            """
            SELECT id, candidate_count, provider_count, execute_allowed,
                   requires_confirmation, propose_only, observe_only, blocked,
                   providers_json, outcome, error, created_at
            FROM agency_evaluations
            ORDER BY created_at DESC
            LIMIT 1
            """,
        )
        total = sqlite_rows(db_path, "SELECT COUNT(*) AS count FROM agency_evaluations")[0]["count"]
        if total > after_count and rows:
            return rows[0]
        time.sleep(0.5)
    fail("no new agency_evaluations row was recorded after agency config patch")


def latest_decision_rowid(db_path: Path) -> int:
    rows = sqlite_rows(db_path, "SELECT COALESCE(MAX(rowid), 0) AS rowid FROM agency_decisions")
    return int(rows[0]["rowid"] or 0)


def wait_for_decision_outcomes(db_path: Path, after_rowid: int, timeout_seconds: int, require_execution_outcome: bool) -> List[Dict[str, Any]]:
    terminal_execution_outcomes = {"executed", "execution_failed", "execution_skipped_no_runner"}
    deadline = time.time() + timeout_seconds
    last_rows: List[Dict[str, Any]] = []
    while time.time() < deadline:
        rows = sqlite_rows(
            db_path,
            """
            SELECT rowid, id, candidate_id, summary, scope, action_class, disposition, reason, outcome, created_at
            FROM agency_decisions
            WHERE rowid > ?
            ORDER BY rowid DESC
            LIMIT 50
            """,
            (after_rowid,),
        )
        if rows:
            last_rows = rows
            if not require_execution_outcome or any(row.get("outcome") in terminal_execution_outcomes for row in rows):
                return rows
        time.sleep(0.5)
    if last_rows:
        if require_execution_outcome:
            fail("agency execution outcome did not settle before timeout")
        return last_rows
    fail("no new agency_decisions rows were recorded after agency config patch")


def collect_status(binary: Path, target: Path, evidence_dir: Path, name: str) -> None:
    run([
        str(binary),
        "--config",
        str(target / "roboticus.toml"),
        "--no-draw",
        "--color",
        "never",
        "agency",
        "status",
    ], None, evidence_dir / f"{name}.txt")


def zip_dir(evidence_dir: Path, zip_path: Path) -> None:
    if zip_path.exists():
        zip_path.unlink()
    with zipfile.ZipFile(zip_path, "w", compression=zipfile.ZIP_DEFLATED) as archive:
        for path in sorted(evidence_dir.rglob("*")):
            if path.is_file():
                archive.write(path, path.relative_to(evidence_dir))


def write_json(path: Path, data: Dict[str, Any]) -> None:
    path.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def copy_if_exists(source: Path, dest: Path) -> None:
    if source.exists():
        shutil.copy2(source, dest)


def main() -> None:
    parser = argparse.ArgumentParser(description="Run isolated agency/autonomy release drill.")
    parser.add_argument("--target", type=Path, default=DEFAULT_TARGET, help="non-production Roboticus home")
    parser.add_argument("--repo-root", type=Path, default=Path.cwd(), help="Roboticus repository root")
    parser.add_argument("--fresh", action="store_true", help="create a fresh target first using the managed test-instance mechanic")
    parser.add_argument("--seed-memory-candidate", action="store_true", help="seed an evidence-backed memory candidate")
    parser.add_argument("--expect-candidate", action="store_true", help="fail unless the agency evaluation finds a candidate")
    parser.add_argument("--model", default="ollama/gemma3:4b-it-qat", help="placeholder model used only when a fresh test config has no primary")
    parser.add_argument("--cloud-token-daily-limit", type=int, default=0, help="intentional non-production cloud token budget for autonomous execution proof")
    parser.add_argument("--timeout", type=int, default=60, help="seconds to wait for daemon/evaluation evidence")
    parser.add_argument("--out", type=Path, default=None, help="evidence zip output path")
    args = parser.parse_args()
    if args.cloud_token_daily_limit < 0:
        fail("--cloud-token-daily-limit must be >= 0")

    repo_root = canonical(args.repo_root)
    target = ensure_non_production_target(args.target)
    evidence_dir = Path(tempfile.mkdtemp(prefix="roboticus-agency-autonomy-drill-", dir=_soak_work_dir()))
    zip_path = canonical(args.out) if args.out else repo_root / "roboticus-v1.1.0-agency-autonomy-evidence.zip"
    summary: Dict[str, Any] = {
        "target": str(target),
        "repo_root": str(repo_root),
        "evidence_dir": str(evidence_dir),
        "zip_path": str(zip_path),
        "production_paths_used": False,
        "seed_memory_candidate": args.seed_memory_candidate,
        "expect_candidate": args.expect_candidate,
        "ok": False,
    }
    proc: Optional[subprocess.Popen[str]] = None
    try:
        if args.fresh:
            manager = repo_root / "scripts" / "manage-roboticus-test-instance.py"
            if target.exists():
                fail(f"fresh target already exists; use manage-roboticus-test-instance.py refresh or remove test target: {target}")
            run([sys.executable, str(manager), "fresh", "--target", str(target), "--json"], repo_root, evidence_dir / "fresh-home.log")
        if not (target / "roboticus.toml").exists():
            fail(f"target is not prepared; run hydrate/refresh/fresh first or pass --fresh: {target}")

        copy_if_exists(target / "roboticus.toml", evidence_dir / "roboticus.toml.original")
        summary["startable_config_model_patch"] = ensure_startable_config(target, args.model)
        summary["startable_config_model"] = args.model
        summary["agency_disabled_for_controlled_start"] = normalize_agency_disabled_for_controlled_start(target)
        copy_if_exists(target / "roboticus.toml", evidence_dir / "roboticus.toml.before")
        db_path = configured_database_path(target)
        summary["database"] = str(db_path)
        binary = build_binary(repo_root, evidence_dir)
        summary["binary"] = str(binary)
        commit = subprocess.check_output(["git", "rev-parse", "HEAD"], cwd=str(repo_root), text=True).strip()
        summary["commit"] = commit

        port = find_free_port()
        summary["port"] = port
        proc = start_daemon(binary, target, port, evidence_dir, repo_root)
        wait_for_health(port, args.timeout)

        collect_status(binary, target, evidence_dir, "agency-status-before")
        before_count = sqlite_rows(db_path, "SELECT COUNT(*) AS count FROM agency_evaluations")[0]["count"]
        before_decision_rowid = latest_decision_rowid(db_path)
        summary["agency_evaluations_before"] = before_count
        summary["agency_decision_rowid_before"] = before_decision_rowid
        if args.seed_memory_candidate:
            seed_memory_candidate(db_path)

        patch = {
            "agency": {
                "enabled": True,
                "agency_level": "aggressive",
                "autonomy_level": "never_ask_not_recommended",
                "cadence_minutes": 1,
                "max_concurrent_tasks": 1,
                "cloud_token_daily_limit": args.cloud_token_daily_limit,
                "allowed_scopes": ["scheduler", "tasks", "memory"],
                "allowed_action_classes": ["observe", "summarize", "diagnose"],
                "quiet_hours_start": "",
                "quiet_hours_end": "",
                "notification_policy": "every_action",
            }
        }
        with WebSocketClient("127.0.0.1", port, "/ws", evidence_dir / "websocket-events.jsonl") as ws:
            ws.send_json({"type": "subscribe", "topics": ["agency", "config"]})
            ws.send_json({
                "type": "control",
                "data": {
                    "command": "agency.config.patch",
                    "patch": patch,
                    "confirm_authority": True,
                    "confirm_unsafe": True,
                    "confirmation_text": AUTHORITY_CONFIRMATION,
                },
            })
            updated = ws.receive_json_until(["agency.config.updated", "agency.config.error"], args.timeout)
            summary["websocket_update"] = updated
            if updated.get("type") != "agency.config.updated":
                fail("agency config websocket patch failed; see websocket-events.jsonl")
            assert_config_patch_target(updated, target, summary)
            runtime = (updated.get("data") or {}).get("runtime") or {}
            if runtime.get("status") != "applied" or runtime.get("restart_required") is not False or runtime.get("loop_active") is not True:
                fail(f"agency runtime patch did not apply live loop: {runtime}")

        evaluation = wait_for_new_evaluation(db_path, before_count, args.timeout)
        decisions = wait_for_decision_outcomes(
            db_path,
            before_decision_rowid,
            args.timeout,
            require_execution_outcome=int(evaluation.get("execute_allowed") or 0) > 0,
        )
        collect_status(binary, target, evidence_dir, "agency-status-after")
        copy_if_exists(target / "roboticus.toml", evidence_dir / "roboticus.toml.after")

        if args.expect_candidate and int(evaluation.get("candidate_count") or 0) < 1:
            fail("expected at least one agency candidate, but latest evaluation recorded none")
        if args.seed_memory_candidate and not any(row.get("candidate_id") == "memory-diagnose-agency-drill-unresolved-question" for row in decisions):
            fail("seeded memory candidate did not produce a durable agency decision")

        summary["latest_evaluation"] = evaluation
        summary["latest_decisions"] = decisions
        summary["ok"] = True
    finally:
        if proc is not None:
            stop_daemon(proc)
        summary["daemon_exit_code"] = proc.poll() if proc is not None else None
        write_json(evidence_dir / "summary.json", summary)
        write_json(evidence_dir / "summary.sha256.json", {
            "summary_sha256": hashlib.sha256((evidence_dir / "summary.json").read_bytes()).hexdigest(),
        })
        zip_dir(evidence_dir, zip_path)

    print(f"Evidence bundle: {zip_path}")
    if not summary.get("ok"):
        fail(f"agency/autonomy drill failed; see {evidence_dir / 'summary.json'}")
    print("Agency/autonomy drill passed")


if __name__ == "__main__":
    main()
