"""Route the complete Git pre-push ref list to the appropriate checks."""

from __future__ import annotations

import re
import subprocess
import sys

from scripts.push_go_scope import select_go_tests

PRIVATE_KEY_MARKERS = (
    b"BEGIN RSA PRIVATE KEY",
    b"BEGIN DSA PRIVATE KEY",
    b"BEGIN EC PRIVATE KEY",
    b"BEGIN OPENSSH PRIVATE KEY",
    b"BEGIN PRIVATE KEY",
    b"PuTTY-User-Key-File-2",
    b"BEGIN SSH2 ENCRYPTED PRIVATE KEY",
    b"BEGIN PGP PRIVATE KEY BLOCK",
    b"BEGIN ENCRYPTED PRIVATE KEY",
    b"BEGIN OpenVPN Static key V1",
)

OID = re.compile(r"(?:[a-f0-9]{40}|[a-f0-9]{64})")
CONFLICT = re.compile(rb"^(?:<{7}|={7}|>{7}|\|{7})(?: |\r?$)", re.MULTILINE)


def git(*args: str) -> bytes:
    return subprocess.check_output(("git", *args), stderr=subprocess.PIPE, timeout=30)


def ordinary_markdown(path: bytes) -> bool:
    name = path.rsplit(b"/", 1)[-1].lower()
    return name.endswith(b".md") and name != b"agents.md"


def changed_files(updates):
    files_by_commit: dict[str, set[bytes]] = {}
    for local, remote in updates:
        git("merge-base", "--is-ancestor", remote, local)
        for commit in (
            git("rev-list", f"{remote}..{local}").decode("ascii").splitlines()
        ):
            if commit in files_by_commit:
                continue
            files = set(
                git(
                    "diff-tree",
                    "--no-commit-id",
                    "--name-only",
                    "--no-renames",
                    "-r",
                    "-m",
                    "-z",
                    commit,
                )
                .rstrip(b"\0")
                .split(b"\0")
            ) - {b""}
            files_by_commit[commit] = files
    return files_by_commit


def markdown_push(updates: list[tuple[str, str]]) -> bool:
    return check_markdown_batch(changed_files(updates))


def check_markdown_batch(files_by_commit):
    if any(not ordinary_markdown(path) for files in files_by_commit.values() for path in files):
        return False
    return check_documents(files_by_commit)


def check_documents(files_by_commit):
    if not any(files_by_commit.values()):
        return False

    for commit, files in files_by_commit.items():
        git("show", "--format=", "--check", "--diff-merges=first-parent", commit)
        for path in files:
            name = path.decode("utf-8")
            entry = git("ls-tree", "-z", commit, "--", f":(literal){name}")
            if not entry:  # Deleted Markdown file.
                continue
            mode, kind, blob = entry.partition(b"\t")[0].decode("ascii").split()
            if kind != "blob" or mode != "100644":
                return False
            if int(git("cat-file", "-s", blob)) > 1024 * 1024:
                raise ValueError(f"Markdown file exceeds 1 MiB: {name!r}")
            content = git("cat-file", "blob", blob)
            content.decode("utf-8")
            if (
                b"\0" in content
                or CONFLICT.search(content)
                or any(marker in content for marker in PRIVATE_KEY_MARKERS)
            ):
                raise ValueError(
                    f"Invalid Markdown, conflict marker or private key: {name!r}"
                )
    return True



def scoped_packages(files):
    docs = {commit: {p for p in paths if ordinary_markdown(p)}
            for commit, paths in files.items()}
    remaining = {p.decode("utf-8") for commit, paths in files.items() for p in paths - docs[commit]}
    if any(docs.values()) and not check_documents(docs):
        return []
    return select_go_tests(remaining)

def main() -> int:
    updates = []
    branches = True
    files = {}
    try:
        for line in sys.stdin:
            source, local, target, remote = line.split()
            branches &= source.startswith("refs/heads/") and target.startswith("refs/heads/")
            if not OID.fullmatch(local) or not OID.fullmatch(remote):
                raise ValueError("Invalid Git pre-push object ID")
            updates.append((local, remote))
        if not updates:
            return 0
        try:
            files = changed_files(updates) if branches else {}
            fast = check_markdown_batch(files)
        except subprocess.CalledProcessError as error:
            if error.cmd[1] == "show":
                print("MARKDOWN_PUSH_DIFF_CHECK_FAILED", file=sys.stderr)
                return 1
            fast = False
        if fast:
            print("MARKDOWN_PUSH_CHECKS_PASSED")
            return 0

        head = git("rev-parse", "HEAD").decode("ascii").strip()
        if any(local != head and local.strip("0") for local, _ in updates):
            raise ValueError("Full quality gate requires pushing the current HEAD")
        if git("status", "--porcelain").strip():
            raise ValueError("Full quality gate requires a clean checkout")
        packages = scoped_packages(files)
        command = [sys.executable, "scripts/check/project.py", "go"]
        for package in packages:
            command.extend(("--test-package", package))
        print("GO_PUSH_TEST_SCOPE:", ", ".join(packages) if packages else "full", flush=True)
        return subprocess.call(command)
    except (OSError, ValueError, subprocess.SubprocessError) as error:
        print(f"PRE_PUSH_CHECK_FAILED: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main())
