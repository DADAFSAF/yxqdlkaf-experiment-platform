"""Resolve reverse Go dependencies for a known fast-forward push."""

import json
import os
import subprocess
from pathlib import Path, PurePosixPath

SCOPES = ("cmd", "config", "integrations", "internal", "tests")
SHARED_PREFIXES = ("internal/common/", "internal/contract/")
FIELDS = "Dir,ImportPath,Imports,TestImports,XTestImports"


def go_packages(goos=None):
    env = os.environ.copy()
    if goos:
        env.update(GOOS=goos, CGO_ENABLED="0")
    raw = subprocess.check_output(
        ["go", "list", "-mod=readonly", f"-json={FIELDS}", *(f"./{p}/..." for p in SCOPES)],
        env=env, stderr=subprocess.PIPE, timeout=60,
    ).decode("utf-8")
    decoder = json.JSONDecoder()
    raw = raw.lstrip()
    while raw:
        package, end = decoder.raw_decode(raw)
        yield package
        raw = raw[end:].lstrip()


def affected_packages(paths, native, linux, root):
    directories = {PurePosixPath(path).parent.as_posix() for path in paths}
    owners = {}
    users = {}
    for package in (*native, *linux):
        name = package["ImportPath"]
        directory = Path(package["Dir"]).resolve().relative_to(root).as_posix()
        owners.setdefault(directory, set()).add(name)
        for field in ("Imports", "TestImports", "XTestImports"):
            for dependency in package.get(field, []):
                users.setdefault(dependency, set()).add(name)
    if not directories <= owners.keys():
        return []
    affected = set().union(*(owners[d] for d in directories))
    pending = list(affected)
    while pending:
        downstream = users.get(pending.pop(), set()) - affected
        affected.update(downstream)
        pending.extend(downstream)
    return sorted(affected & {p["ImportPath"] for p in native})


def select_go_tests(paths):
    """Return native test packages, or empty to request the full gate."""
    if not paths or any(
        not path.endswith(".go") or path.split("/", 1)[0] not in SCOPES
        or path.startswith(SHARED_PREFIXES)
        for path in paths
    ):
        return []
    try:
        return affected_packages(paths, list(go_packages()), list(go_packages("linux")), Path.cwd().resolve())
    except (OSError, ValueError, KeyError, subprocess.SubprocessError):
        return []
