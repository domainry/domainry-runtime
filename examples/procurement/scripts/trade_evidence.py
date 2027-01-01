"""Keep local engineering results separate from independent business sign-off."""
from contextlib import contextmanager
from datetime import datetime, timezone
import hashlib
import json
import os
from pathlib import Path
import subprocess
import time


def digest(path):
    h = hashlib.sha256()
    with path.open("rb") as stream:
        for part in iter(lambda: stream.read(1024 * 1024), b""):
            h.update(part)
    return h.hexdigest()


def artifacts(root):
    return {"host_sha256": digest(root / "bin/procurement"),
            "frontend_sha256": digest(root / "frontend/source-owned-app.tar")}


def revision(root):
    manifest = root / "trade-project.json"
    if manifest.is_symlink():
        raise RuntimeError("refusing a linked project manifest")
    if manifest.exists():
        # A standalone archive has no Runtime checkout. Bind the exact
        # project, including untracked files, regardless of enclosing repos.
        raw = manifest.read_bytes()
        project = json.loads(raw)
        if project["module"] != "domainry.local/trade":
            raise RuntimeError("unexpected standalone project")
        files = {}
        for directory, dirs, names in os.walk(root):
            folder = Path(directory)
            if folder == root:
                dirs[:] = [name for name in dirs if name not in (".git", ".artifacts")]
            if any((folder / name).is_symlink() for name in dirs):
                raise RuntimeError("linked directory in trade project")
            for name in names:
                path = folder / name
                if path == manifest:
                    continue
                relative = path.relative_to(root).as_posix()
                if path.is_symlink() or not path.is_file() or relative not in project["files"]:
                    raise RuntimeError(f"unexpected trade project file: {relative}")
                files[relative] = digest(path)
                if files[relative] != project["files"][relative]:
                    raise RuntimeError(f"changed trade project file: {relative}")
        if files != project["files"]:
            raise RuntimeError("missing trade project files")
        return {"project_sha256": hashlib.sha256(raw).hexdigest(),
                "runtime_version": project["runtime_version"], "workspace_sha256": files}
    if (root / "go.mod").read_text().splitlines()[0] != "module github.com/domainry/domainry-runtime":
        raise RuntimeError("missing standalone project manifest")
    # Include untracked example sources. A repository revision alone does not
    # identify what was built in a development workspace.
    head = subprocess.run(["git", "rev-parse", "HEAD"], cwd=root, capture_output=True, text=True, check=True)
    files = [root / name for name in ("go.mod", "go.sum")]
    for directory in ("examples/procurement", "examples/inventory"):
        files.extend(path for path in (root / directory).rglob("*")
                     if not path.is_symlink() and path.is_file() and path.suffix in {".go", ".py", ".js", ".sh", ".css", ".html", ".json"})
    return {"runtime_head": head.stdout.strip(),
            "workspace_sha256": {str(path.relative_to(root)): digest(path) for path in sorted(files)}}


@contextmanager
def record(directory: Path, batch: str, browser: str):
    if not __debug__:
        raise RuntimeError("browser checks require Python assertions")
    if directory.is_symlink() or directory.parent.is_symlink():
        raise RuntimeError("refusing a linked review directory")
    directory.mkdir(parents=True, exist_ok=True, mode=0o700)
    if directory.stat().st_mode & 0o077:
        raise RuntimeError("review evidence requires a private directory")
    path = directory / f"trade-check-{batch}.json"
    root = directory.parents[1]
    started = time.monotonic()
    report = {
        "kind": "local_trade_browser_check", "batch": batch,
        "started_utc": datetime.now(timezone.utc).isoformat(),
        "engine": "sqlite", "chrome": browser, "phase": "prepare", "outcome": "incomplete",
        "independent_acceptance": None, "human_minutes": None, "cost": None,
    }
    # Never persist request bodies, authentication data or exception text.
    with path.open("x", encoding="utf-8") as stream:
        json.dump(report, stream, ensure_ascii=False)
        stream.flush()
        try:
            report["source"] = revision(root)
            yield report
            if report["source"] != revision(root) or report["initial_build"] != report["restart_build"]:
                raise RuntimeError("project source or build changed during verification")
            if report["before_restart"] != report["after_restart"]:
                raise RuntimeError("stock changed across the restart")
            report.update(outcome="passed", phase="complete")
        except BaseException as error:
            report.update(outcome="failed", failure_type=type(error).__name__)
            raise
        finally:
            report["elapsed_ms"] = round((time.monotonic() - started) * 1000)
            stream.seek(0)
            json.dump(report, stream, ensure_ascii=False, indent=2)
            stream.write("\n")
            stream.truncate()
            print("Local browser evidence:", path, flush=True)
