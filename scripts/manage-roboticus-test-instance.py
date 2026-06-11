#!/usr/bin/env python3
"""
Create and refresh isolated Roboticus test homes.

The production root is read-only. This utility validates a source home,
creates a reusable archive with SQLite-safe database snapshots, and hydrates
non-production test homes from that archive. Tests must run against hydrated or
fresh homes, never against ~/.roboticus directly.
"""
from __future__ import annotations

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sqlite3
import stat
import sys
import tarfile
import tempfile
import time
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional, Tuple

SUBCOMMANDS = ("health", "archive", "hydrate", "refresh", "fresh", "verify-provider")
MANIFEST_NAME = "archive_manifest.json"
DEFAULT_SOURCE = Path.home() / ".roboticus"
DEFAULT_TARGET = Path.home() / ".roboticus-dev"
DEFAULT_ARCHIVE_DIR = Path.home() / ".roboticus-test-archives"
ACTIVE_SQLITE_SIDECAR_SUFFIXES = ("-wal", "-shm", "-journal")


def fail(message: str) -> None:
    raise SystemExit(f"Error: {message}")


def canonical(path: Path) -> Path:
    return path.expanduser().resolve()


def ensure_not_same_path(source: Path, target: Path) -> None:
    source_resolved = canonical(source)
    target_resolved = canonical(target)
    if source_resolved == target_resolved:
        fail("source and target resolve to the same path")


def ensure_safe_target(source: Path, target: Path) -> None:
    ensure_not_same_path(source, target)
    source_resolved = canonical(source)
    target_resolved = canonical(target)
    if source_resolved in target_resolved.parents:
        fail("target must not be inside the production/source root")
    if target_resolved in source_resolved.parents:
        fail("source must not be inside the target root")


def sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as fh:
        for chunk in iter(lambda: fh.read(1024 * 1024), b""):
            digest.update(chunk)
    return digest.hexdigest()


def first_toml_string(content: str, key: str) -> Optional[str]:
    pattern = re.compile(rf"(?m)^\s*{re.escape(key)}\s*=\s*('([^']*)'|\"((?:[^\"\\]|\\.)*)\")")
    match = pattern.search(content)
    if not match:
        return None
    if match.group(2) is not None:
        return match.group(2)
    return bytes(match.group(3), "utf-8").decode("unicode_escape")


def section_body(content: str, section: str) -> Optional[str]:
    pattern = re.compile(rf"(?ms)^\[{re.escape(section)}\]\n(.*?)(?=^\[|\Z)")
    match = pattern.search(content)
    if not match:
        return None
    return match.group(1)


def toml_section_string(content: str, section: str, key: str) -> Optional[str]:
    body = section_body(content, section)
    if body is None:
        return None
    return first_toml_string(body, key)


def configured_database_path(root: Path, config_text: str) -> Path:
    raw = toml_section_string(config_text, "database", "path")
    if not raw:
        return canonical(root / "roboticus.db")
    path = Path(os.path.expanduser(raw))
    if not path.is_absolute():
        path = root / path
    return canonical(path)


def configured_path(config_text: str, section: str, key: str, root: Path, fallback: Path) -> Path:
    raw = toml_section_string(config_text, section, key)
    if not raw:
        raw = first_toml_string(config_text, key) if not section else None
    if not raw:
        return canonical(fallback)
    path = Path(os.path.expanduser(raw))
    if not path.is_absolute():
        path = root / path
    return canonical(path)


def sqlite_quick_check(path: Path) -> List[str]:
    conn = connect_sqlite_readonly(path)
    try:
        return [row[0] for row in conn.execute("PRAGMA quick_check").fetchall()]
    except sqlite3.OperationalError:
        conn.close()
        conn = connect_sqlite_readonly(path, immutable=True)
        return [row[0] for row in conn.execute("PRAGMA quick_check").fetchall()]
    finally:
        conn.close()


def connect_sqlite_readonly(path: Path, immutable: bool = False) -> sqlite3.Connection:
    uri = f"file:{path}?mode=ro"
    if immutable:
        uri = f"{uri}&immutable=1"
    return sqlite3.connect(uri, uri=True)


def copy_sqlite_database(source_db: Path, target_db: Path) -> Dict[str, Any]:
    target_db.parent.mkdir(parents=True, exist_ok=True)
    quick = sqlite_quick_check(source_db)
    if quick != ["ok"]:
        fail(f"source database quick_check failed for {source_db}: {' | '.join(quick)}")
    temp_target = target_db.with_name(target_db.name + ".tmp")
    if temp_target.exists():
        temp_target.unlink()
    source = connect_sqlite_readonly(source_db)
    try:
        target = sqlite3.connect(str(temp_target))
        try:
            try:
                source.backup(target)
            except sqlite3.OperationalError:
                source.close()
                source = connect_sqlite_readonly(source_db, immutable=True)
                source.backup(target)
        finally:
            target.close()
    finally:
        source.close()
    target_quick = sqlite_quick_check(temp_target)
    for suffix in ACTIVE_SQLITE_SIDECAR_SUFFIXES:
        temp_target.with_name(temp_target.name + suffix).unlink(missing_ok=True)
    if target_quick != ["ok"]:
        temp_target.unlink(missing_ok=True)
        fail(f"copied database quick_check failed for {target_db}: {' | '.join(target_quick)}")
    temp_target.replace(target_db)
    return {
        "path": str(source_db),
        "sha256": sha256_file(source_db),
        "bytes": source_db.stat().st_size,
        "quick_check": quick,
    }


def is_active_sqlite_sidecar(path: Path) -> bool:
    return any(path.name.endswith(suffix) for suffix in ACTIVE_SQLITE_SIDECAR_SUFFIXES)


def discover_database_files(root: Path, active_db: Path) -> List[Path]:
    databases = {canonical(active_db)}
    for path in root.rglob("*.db"):
        if path.is_file():
            databases.add(canonical(path))
    return sorted(databases)


def copy_tree_without_live_sqlite(source: Path, target: Path, excluded: Iterable[Path]) -> List[Dict[str, str]]:
    excluded_resolved = {canonical(path) for path in excluded if path.exists()}
    omitted: List[Dict[str, str]] = []

    def ignore(directory: str, names: List[str]) -> List[str]:
        ignored: List[str] = []
        for name in names:
            candidate = Path(directory) / name
            try:
                resolved = canonical(candidate)
            except FileNotFoundError:
                continue
            if resolved in excluded_resolved or is_active_sqlite_sidecar(candidate):
                ignored.append(name)
                continue
            if not os.access(candidate, os.R_OK):
                ignored.append(name)
                omitted.append({
                    "path": str(candidate),
                    "reason": "unreadable by current user",
                })
        return ignored

    shutil.copytree(source, target, symlinks=True, ignore=ignore)
    return omitted


def path_aliases(path: Path) -> List[str]:
    value = str(path)
    aliases = [value]
    if value.startswith("/private/tmp/"):
        aliases.append("/tmp/" + value[len("/private/tmp/"):])
    if value.startswith("/tmp/"):
        aliases.append("/private/tmp/" + value[len("/tmp/"):])
    return list(dict.fromkeys(aliases))


def rewrite_toml_paths(root: Path, source_root: Path, target_root: Path) -> None:
    sources = path_aliases(source_root)
    target = str(target_root)
    for path in root.rglob("*.toml"):
        if not path.is_file():
            continue
        text = path.read_text(encoding="utf-8")
        rewritten = text
        for source in sources:
            rewritten = rewritten.replace(source, target)
        if rewritten != text:
            path.write_text(rewritten, encoding="utf-8")


def write_json(path: Path, data: Dict[str, Any]) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(json.dumps(data, indent=2, sort_keys=True) + "\n", encoding="utf-8")


def run_health(root: Path) -> Dict[str, Any]:
    root = canonical(root)
    config_path = root / "roboticus.toml"
    checks: Dict[str, Any] = {
        "root": str(root),
        "production_root_read_only": True,
        "exists": root.exists(),
        "config_exists": config_path.exists(),
        "required_paths": {},
        "databases": [],
        "warnings": [],
        "ok": False,
    }
    if not root.exists():
        return checks
    if not config_path.exists():
        return checks
    config_text = config_path.read_text(encoding="utf-8")
    active_db = configured_database_path(root, config_text)
    path_checks = {
        "providers_file": configured_path(config_text, "", "providers_file", root, root / "providers.toml"),
        "workspace": configured_path(config_text, "agent", "workspace", root, root / "workspace"),
        "log_dir": configured_path(config_text, "server", "log_dir", root, root / "logs"),
        "database": active_db,
        "keystore": root / "keystore.enc",
        "skills": root / "skills",
        "plugins": root / "plugins",
    }
    optional_paths = {"keystore"}
    for name, path in path_checks.items():
        checks["required_paths"][name] = {
            "path": str(path),
            "exists": path.exists(),
            "required": name not in optional_paths,
            "kind": "dir" if path.is_dir() else "file" if path.is_file() else "missing",
        }
    db_files = discover_database_files(root, active_db)
    for db_path in db_files:
        entry: Dict[str, Any] = {
            "path": str(db_path),
            "active": db_path == active_db,
            "exists": db_path.exists(),
        }
        if db_path.exists():
            try:
                entry["quick_check"] = sqlite_quick_check(db_path)
                entry["ok"] = entry["quick_check"] == ["ok"]
                entry["bytes"] = db_path.stat().st_size
            except Exception as exc:
                entry["ok"] = False
                entry["error"] = str(exc)
        checks["databases"].append(entry)
    for legacy in root.glob("*.corrupt.*"):
        checks["warnings"].append(f"legacy corrupt artifact present: {legacy.name}")
    checks["ok"] = (
        checks["exists"]
        and checks["config_exists"]
        and all(item["exists"] for item in checks["required_paths"].values() if item.get("required", True))
        and all(item.get("ok") for item in checks["databases"] if item.get("active"))
    )
    return checks


def create_archive(source: Path, archive_path: Path) -> Dict[str, Any]:
    source = canonical(source)
    archive_path = archive_path.expanduser()
    if not source.exists():
        fail(f"source root does not exist: {source}")
    health = run_health(source)
    if not health.get("ok"):
        fail(f"source health failed; run health for details: {source}")
    config_text = (source / "roboticus.toml").read_text(encoding="utf-8")
    active_db = configured_database_path(source, config_text)
    database_files = [active_db]
    archive_path.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="roboticus-test-archive-") as tmp:
        tmp_root = Path(tmp) / "root"
        omitted_artifacts = copy_tree_without_live_sqlite(source, tmp_root, database_files)
        database_manifest = []
        for db_path in database_files:
            relative = db_path.relative_to(source)
            database_manifest.append(copy_sqlite_database(db_path, tmp_root / relative))
        manifest = {
            "created_at": time.strftime("%Y-%m-%dT%H:%M:%S%z", time.localtime()),
            "source_root": str(source),
            "active_database": str(active_db),
            "databases": database_manifest,
            "health": health,
            "omitted_artifacts": omitted_artifacts,
            "contract": "production root is read-only; hydrate/refresh targets only",
        }
        write_json(tmp_root / MANIFEST_NAME, manifest)
        temp_archive = archive_path.with_name(archive_path.name + ".tmp")
        if temp_archive.exists():
            temp_archive.unlink()
        with tarfile.open(temp_archive, "w:gz") as archive:
            archive.add(tmp_root, arcname=".")
        temp_archive.replace(archive_path)
    return {
        "archive": str(archive_path),
        "sha256": sha256_file(archive_path),
        "bytes": archive_path.stat().st_size,
        "source": str(source),
        "omitted_artifacts": omitted_artifacts,
    }


def hydrate_archive(archive_path: Path, target: Path) -> Dict[str, Any]:
    archive_path = canonical(archive_path)
    target = target.expanduser()
    if target.exists():
        fail(f"target.exists() and will not be overwritten without refresh: {target}")
    target.parent.mkdir(parents=True, exist_ok=True)
    with tempfile.TemporaryDirectory(prefix="roboticus-test-hydrate-") as tmp:
        staging = Path(tmp) / "root"
        staging.mkdir()
        with tarfile.open(archive_path, "r:gz") as archive:
            archive.extractall(staging)
        manifest_path = staging / MANIFEST_NAME
        if not manifest_path.exists():
            fail(f"archive missing {MANIFEST_NAME}: {archive_path}")
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        shutil.move(str(staging), str(target))
    source_root = Path(manifest.get("source_root", ""))
    rewrite_toml_paths(target, source_root, canonical(target))
    health = run_health(target)
    if not health.get("ok"):
        fail(f"hydrated target health failed: {target}")
    return {
        "archive": str(archive_path),
        "target": str(canonical(target)),
        "archive_sha256": sha256_file(archive_path),
        "health": health,
    }


def refresh_from_archive(archive_path: Path, target: Path) -> Dict[str, Any]:
    target = target.expanduser()
    if target.exists():
        remove_test_home(target)
    return hydrate_archive(archive_path, target)


def make_writable_and_retry(function: Any, path: str, exc: BaseException) -> None:
    try:
        make_path_writable(Path(path))
        function(path)
    except Exception:
        raise exc


def make_path_writable(path: Path) -> None:
    current_mode = os.stat(path).st_mode
    writable_mode = current_mode | stat.S_IWUSR
    if path.is_dir():
        writable_mode |= stat.S_IXUSR
    os.chmod(path, writable_mode)


def make_tree_writable(target: Path) -> None:
    for root, dirs, files in os.walk(target):
        root_path = Path(root)
        make_path_writable(root_path)
        for name in dirs:
            make_path_writable(root_path / name)
        for name in files:
            make_path_writable(root_path / name)


def remove_test_home(target: Path) -> None:
    make_tree_writable(target)
    if sys.version_info >= (3, 12):
        shutil.rmtree(target, onexc=make_writable_and_retry)
        return
    shutil.rmtree(target, onerror=make_writable_and_retry)


def create_fresh_home(target: Path) -> Dict[str, Any]:
    target = target.expanduser()
    if target.exists():
        fail(f"target.exists() and will not be overwritten without refresh: {target}")
    target.mkdir(parents=True)
    for name in ("backups", "data", "logs", "plugins", "skills", "workspace"):
        (target / name).mkdir(parents=True, exist_ok=True)
    config = f"""providers_file = '{target / "providers.toml"}'

[agent]
name = 'Duncan Test'
id = 'duncan-test'
workspace = '{target / "workspace"}'
autonomy_max_react_turns = 10
autonomy_max_turn_duration_seconds = 90

[server]
port = 18790
bind = 'localhost'
log_dir = '{target / "logs"}'

[database]
path = '{target / "state.db"}'

[models]
primary = ''
fallbacks = []
stream_by_default = false
"""
    (target / "roboticus.toml").write_text(config, encoding="utf-8")
    (target / "providers.toml").write_text("", encoding="utf-8")
    sqlite3.connect(str(target / "state.db")).close()
    health = run_health(target)
    return {
        "target": str(canonical(target)),
        "health": health,
    }


def verify_provider(target: Path, provider: str, model: str, timeout: str, roboticus_bin: str, repo_root: Optional[Path]) -> Dict[str, Any]:
    target = canonical(target)
    health = run_health(target)
    if not health.get("ok"):
        fail(f"target health failed; refresh or hydrate before provider verification: {target}")
    config_path = target / "roboticus.toml"
    command: List[str]
    cwd: Optional[str] = None
    if repo_root is not None:
        repo = canonical(repo_root)
        go_bin = find_executable("go", (Path("/opt/homebrew/bin/go"), Path("/usr/local/bin/go")))
        if not go_bin:
            fail("go executable not found; install Go or pass --roboticus-bin")
        command = [str(go_bin), "run", "."]
        cwd = str(repo)
    else:
        command = [roboticus_bin]
    command.extend([
        "--config",
        str(config_path),
        "--no-draw",
        "--color",
        "never",
        "keystore",
        "verify-provider",
        provider,
    ])
    if model:
        command.extend(["--model", model])
    if timeout:
        command.extend(["--timeout", timeout])
    proc = subprocess.run(command, cwd=cwd, text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    result = {
        "target": str(target),
        "config": str(config_path),
        "provider": provider,
        "model": model,
        "command": command,
        "exit_code": proc.returncode,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "ok": proc.returncode == 0,
    }
    if proc.returncode != 0:
        return result
    return result


def find_executable(name: str, fallbacks: Tuple[Path, ...]) -> Optional[Path]:
    found = shutil.which(name)
    if found:
        return Path(found)
    for path in fallbacks:
        if path.exists() and os.access(path, os.X_OK):
            return path
    return None


def default_archive_path() -> Path:
    stamp = time.strftime("%Y%m%d-%H%M%S", time.localtime())
    return DEFAULT_ARCHIVE_DIR / f"roboticus-production-snapshot-{stamp}.tar.gz"


def print_result(result: Dict[str, Any], json_output: bool) -> None:
    if json_output:
        print(json.dumps(result, indent=2, sort_keys=True))
        return
    for key, value in result.items():
        if key == "health":
            print(f"health.ok {value.get('ok')}")
            continue
        print(f"{key} {value}")


def parse_args() -> argparse.Namespace:
    parser = argparse.ArgumentParser(description="Manage isolated Roboticus test homes.")
    parser.add_argument("command", choices=SUBCOMMANDS)
    parser.add_argument("--source", type=Path, default=DEFAULT_SOURCE)
    parser.add_argument("--target", type=Path, default=DEFAULT_TARGET)
    parser.add_argument("--archive", type=Path, default=None)
    parser.add_argument("--provider", default="")
    parser.add_argument("--model", default="")
    parser.add_argument("--timeout", default="30s")
    parser.add_argument("--roboticus-bin", default="roboticus")
    parser.add_argument("--repo-root", type=Path, default=None)
    parser.add_argument("--json", action="store_true")
    return parser.parse_args()


def main() -> None:
    args = parse_args()
    if args.command == "health":
        print_result(run_health(args.source), args.json)
        return
    if args.command == "archive":
        archive_path = args.archive or default_archive_path()
        print_result(create_archive(args.source, archive_path), args.json)
        return
    if args.command == "hydrate":
        if not args.archive:
            fail("--archive is required for hydrate")
        ensure_safe_target(args.source, args.target)
        print_result(hydrate_archive(args.archive, args.target), args.json)
        return
    if args.command == "refresh":
        if not args.archive:
            fail("--archive is required for refresh")
        ensure_safe_target(args.source, args.target)
        print_result(refresh_from_archive(args.archive, args.target), args.json)
        return
    if args.command == "fresh":
        ensure_safe_target(args.source, args.target)
        print_result(create_fresh_home(args.target), args.json)
        return
    if args.command == "verify-provider":
        ensure_safe_target(args.source, args.target)
        if not args.provider:
            fail("--provider is required for verify-provider")
        result = verify_provider(args.target, args.provider, args.model, args.timeout, args.roboticus_bin, args.repo_root)
        print_result(result, args.json)
        if not result.get("ok"):
            raise SystemExit(result.get("exit_code") or 1)
        return


if __name__ == "__main__":
    main()
