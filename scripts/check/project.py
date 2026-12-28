"""Repository checks used by local hooks and Go CI."""

import argparse
from pathlib import Path
import subprocess
import sys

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


def go_checks():
    scopes = ("cmd", "internal", "tests")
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
        statuses.append(run([*command, *packages]).returncode)
    return int(any(statuses))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=("gofmt", "go"))
    parser.add_argument("files", nargs="*")
    args = parser.parse_args()
    if args.mode == "gofmt":
        return gofmt(args.files)
    return go_checks()


if __name__ == "__main__":
    try:
        sys.exit(main())
    except OSError as error:
        print(error, file=sys.stderr)
        sys.exit(2)
