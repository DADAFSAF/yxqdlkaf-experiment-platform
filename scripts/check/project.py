"""Repository checks used by local hooks and Go CI."""

import argparse
import json
import subprocess
import sys
import tempfile
from pathlib import Path

if __package__:
    from .architecture import architecture
else:
    from architecture import architecture

ROOT = Path(__file__).resolve().parents[2]


def run(command, *, cwd=ROOT, capture=False):
    print(subprocess.list2cmdline(command), flush=True)
    return subprocess.run(
        command, cwd=cwd, stdin=subprocess.DEVNULL, check=False,
        capture_output=capture, text=True, encoding="utf-8", errors="replace",
    )


def gofmt(files):
    if not files:
        print("gofmt: skipped (no Go files)")
        return 0
    result = run(["gofmt", "-l", *files], capture=True)
    if result.stdout:
        print(result.stdout, end="")
    if result.stderr:
        print(result.stderr, end="", file=sys.stderr)
    return int(bool(result.returncode or result.stdout))


RESTORE_CASES = {
    "TestMaintenanceBackup",
    "TestMaintenanceBackup/scenario_copy",
    "TestMaintenanceBackup/privilege_drift",
    "TestRestoreScenarioWithoutCatalog",
    "TestRunStorageReadiness",
}


def test_with_restore_checks(command):
    """Read the Go event stream once without retaining all package logs in memory."""
    print(subprocess.list2cmdline(command), flush=True)
    with tempfile.TemporaryFile(mode="w+", encoding="utf-8", errors="replace") as events:
        result = subprocess.run(
            command, cwd=ROOT, stdin=subprocess.DEVNULL, stdout=events, check=False,
        )
        events.seek(0)
        return require_restore_results(events, result.returncode)


def require_restore_results(events, returncode):
    """A successful package exit alone can hide missing databases or skipped tests."""
    pending = RESTORE_CASES.copy()
    for event in map(json.loads, events):
        if (
            event.get("Package") == "github.com/DADAFSAF/yxqdlkaf-experiment-platform/cmd/platform"
            and event["Action"] == "pass"
        ):
            pending.discard(event.get("Test"))
        if event["Action"] in {"output", "build-output"} and (returncode or "Test" not in event):
            print(event["Output"], end="")
    if pending:
        print("Missing required PostgreSQL passes:", ", ".join(sorted(pending)), file=sys.stderr)
    else:
        print("Required PostgreSQL tests passed:", ", ".join(sorted(RESTORE_CASES)))
    return int(bool(returncode or pending))


def go_checks(*, require_restore=False, test_packages=()):
    scopes = ("cmd", "config", "integrations", "internal", "tests")
    files_by_scope = {
        name: sorted((ROOT / name).rglob("*.go")) for name in scopes
    }
    files = [str(path.relative_to(ROOT)) for paths in files_by_scope.values() for path in paths]
    statuses = [
        gofmt(files),
        run([sys.executable, "-m", "unittest", "discover", "-s", "tests",
             "-p", "test_architecture_gate.py"]).returncode,
        architecture(run),
    ]
    packages = [f"./{name}/..." for name, paths in files_by_scope.items() if paths]
    if not packages:
        print("vet/build/test: skipped (no platform Go packages)")
        return int(any(statuses))
    for verb in ("vet", "build", "test"):
        command = ["go", verb]
        if verb == "test":
            command.append("-count=1")
            if require_restore:
                statuses.append(test_with_restore_checks([*command, "-json", *packages]))
                continue
        selected = test_packages if verb == "test" and test_packages else packages
        statuses.append(run([*command, *selected]).returncode)
    return int(any(statuses))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("gofmt", "go"))
    parser.add_argument("files", nargs="*")
    parser.add_argument("--require-restore", action="store_true")
    parser.add_argument("--test-package", action="append", default=[])
    args = parser.parse_args()
    if args.mode == "gofmt":
        return gofmt(args.files)
    return go_checks(require_restore=args.require_restore, test_packages=args.test_package)


if __name__ == "__main__":
    try:
        sys.exit(main())
    except OSError as error:
        print(error, file=sys.stderr)
        sys.exit(2)
