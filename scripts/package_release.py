"""构建一次固定 Linux 静态二进制及统一清单，不操作目标主机。"""

import argparse
import hashlib
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from collections.abc import Iterator
from contextlib import contextmanager
from datetime import UTC, datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
PROJECT_ID = "yxqdlkaf-experiment-platform"


def git(*arguments: str) -> str:
    executable = shutil.which("git")
    if executable is None:
        raise ValueError("git_required")
    return subprocess.check_output(
        [executable, *arguments], cwd=ROOT, text=True
    ).strip()


@contextmanager
def release_lock(path: Path) -> Iterator[None]:
    # Leave the lock inode in place. Closing the handle (also on process
    # exit) releases ownership without a stale PID or unlink race.
    with path.open("a+b") as handle:
        try:
            if sys.platform == "win32":
                import msvcrt

                handle.seek(0)
                msvcrt.locking(handle.fileno(), msvcrt.LK_NBLCK, 1)
            else:
                import fcntl

                fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except OSError as exc:
            raise ValueError("release_build_in_progress") from exc
        yield


def unique_fields(pairs: list[tuple[str, object]]) -> dict[str, object]:
    result = dict(pairs)
    if len(result) != len(pairs):
        raise ValueError("duplicate field")
    return result


def validate_cache(target: Path, manifest: Path, expected: dict[str, object]) -> None:
    try:
        if any(p.is_symlink() or not p.is_file() for p in (target, manifest)):
            raise ValueError("incomplete release")
        with manifest.open("rb") as source:
            raw = source.read(65537)
        if len(raw) > 65536:
            raise ValueError("oversized manifest")
        data = json.loads(raw.decode("utf-8"), object_pairs_hook=unique_fields)
        stamp = data.get("built_at") if isinstance(data, dict) else None
        if not isinstance(stamp, str) or not re.fullmatch(
            r"[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}:[0-9]{2}(?:\.[0-9]+)?(?:Z|[+-](?:[01][0-9]|2[0-3]):[0-5][0-9])",
            stamp,
        ):
            raise ValueError("invalid timestamp")
        if datetime.fromisoformat(stamp) == datetime.min.replace(tzinfo=UTC):
            raise ValueError("zero timestamp")
        with target.open("rb") as stream:
            digest = hashlib.file_digest(stream, "sha256").hexdigest()
        if data != {**expected, "built_at": stamp, "sha256": digest}:
            raise ValueError("manifest mismatch")
    except (OSError, ValueError, RecursionError) as exc:
        raise ValueError("existing_release_invalid") from exc


def check_source(revision: str) -> None:
    if git("rev-parse", "HEAD") != revision or git("status", "--porcelain"):
        raise ValueError("release_source_changed")


def build(architecture: str) -> Path:
    if architecture not in {"amd64", "arm64"}:
        raise ValueError("release_architecture_invalid")
    project_id = os.environ.get("INFRA_RELEASE_PROJECT_ID", PROJECT_ID)
    if project_id != PROJECT_ID:
        raise ValueError("release_project_id_invalid")
    executable = shutil.which("go")
    if executable is None:
        raise ValueError("go_toolchain_required")
    if git("status", "--porcelain"):
        raise ValueError("release_requires_clean_source")
    revision = git("rev-parse", "HEAD")
    output = ROOT / "artifacts" / "release"
    output.mkdir(parents=True, exist_ok=True)
    target = output / f"{project_id}-{revision}-linux-{architecture}"
    with release_lock(output / f".{architecture}.lock"):
        return build_locked(target, architecture, revision, executable)


def build_environment(architecture: str) -> dict[str, str]:
    env = dict(
        os.environ, GOOS="linux", GOARCH=architecture, CGO_ENABLED="0", GOWORK="off"
    )
    if not env.get("INFRA_RELEASE_PROJECT_ID") or env.get("GOPROXY"):
        return env

    # The isolated controller preloads private modules from its frozen inputs.
    # Never ask a public proxy or checksum service about a missing internal module.
    env["GOPROXY"] = "https://goproxy.cn|https://proxy.golang.org|direct"
    env["GOVCS"] = "github.com/DADAFSAF:off," + (
        env.get("GOVCS") or "public:git|hg,private:all"
    )
    for key in ("GONOPROXY", "GONOSUMDB"):
        patterns = env.get(key) or env.get("GOPRIVATE", "")
        env[key] = ",".join(filter(None, ("github.com/DADAFSAF", patterns)))
    return env


def build_locked(
    target: Path, architecture: str, revision: str, executable: str
) -> Path:
    manifest_path = target.with_suffix(".json")
    expected: dict[str, object] = {
        "schema_version": "release-manifest/1",
        "project": PROJECT_ID,
        "deployment_type": "systemd_binary",
        "sources": {"experiment": revision},
        "target": {
            "os": "linux",
            "architecture": {"amd64": "x86_64", "arm64": "aarch64"}[architecture],
        },
        "runtime": {"linkage": "static", "entrypoint": "app", "data_changes": "none"},
    }
    if os.path.lexists(target) or os.path.lexists(manifest_path):
        validate_cache(target, manifest_path, expected)
        check_source(revision)
        return target
    with tempfile.TemporaryDirectory(dir=target.parent) as temporary:
        binary = Path(temporary) / "app"
        subprocess.run(
            [
                executable,
                "build",
                "-mod=readonly",
                "-trimpath",
                "-buildvcs=true",
                "-ldflags=-X main.releaseBuild=infra",
                "-o",
                str(binary),
                "./cmd/platform",
            ],
            cwd=ROOT,
            check=True,
            env=build_environment(architecture),
            stdin=subprocess.DEVNULL,
        )
        check_source(revision)
        manifest = {
            **expected,
            "built_at": datetime.now(UTC).isoformat(),
            "sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
        }
        pending = Path(temporary) / "manifest.json"
        pending.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        # Publish the binary last. Hard links cannot replace a prior candidate.
        try:
            os.link(pending, manifest_path)
            os.link(binary, target)
        finally:
            if (
                not os.path.lexists(target)
                and manifest_path.is_file()
                and pending.samefile(manifest_path)
            ):
                manifest_path.unlink()
    return target


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("amd64", "arm64"), default="amd64")
    print(build(parser.parse_args().arch))
