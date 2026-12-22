"""构建一次固定 Linux 静态二进制及统一清单，不操作目标主机。"""

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import tempfile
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
    manifest_path = target.with_suffix(".json")
    expected_target = {
        "os": "linux",
        "architecture": {"amd64": "x86_64", "arm64": "aarch64"}[architecture],
    }
    runtime = {"linkage": "static", "entrypoint": "app", "data_changes": "none"}
    if target.exists():
        manifest = json.loads(manifest_path.read_text(encoding="utf-8"))
        if (
            manifest.get("schema_version") != "release-manifest/1"
            or manifest.get("deployment_type") != "systemd_binary"
            or manifest.get("target") != expected_target
            or manifest.get("runtime") != runtime
            or manifest["project"] != project_id
            or manifest["sources"] != {"experiment": revision}
            or manifest["sha256"] != hashlib.sha256(target.read_bytes()).hexdigest()
        ):
            raise ValueError("existing_release_invalid")
        return target
    with tempfile.TemporaryDirectory(dir=output) as temporary:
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
            env={
                **os.environ,
                "GOOS": "linux",
                "GOARCH": architecture,
                "CGO_ENABLED": "0",
                "GOWORK": "off",
            },
            stdin=subprocess.DEVNULL,
        )
        if git("rev-parse", "HEAD") != revision or git("status", "--porcelain"):
            raise ValueError("release_source_changed")
        manifest = {
            "schema_version": "release-manifest/1",
            "project": project_id,
            "deployment_type": "systemd_binary",
            "sources": {"experiment": revision},
            "built_at": datetime.now(UTC).isoformat(),
            "target": expected_target,
            "runtime": runtime,
            "sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
        }
        pending = Path(temporary) / "manifest.json"
        pending.write_text(json.dumps(manifest, indent=2) + "\n", encoding="utf-8")
        binary.replace(target)
        pending.replace(manifest_path)
    return target


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--arch", choices=("amd64", "arm64"), default="amd64")
    print(build(parser.parse_args().arch))
