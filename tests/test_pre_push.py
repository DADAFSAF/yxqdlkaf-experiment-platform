"""Verify push routing against actual commit histories."""

import subprocess
from pathlib import Path

import pytest

from scripts import pre_push, push_go_scope


def test_push_classifies_every_commit_and_ref(
    tmp_path: Path, monkeypatch: pytest.MonkeyPatch
) -> None:
    monkeypatch.chdir(tmp_path)
    pre_push.git("init", "-q")
    pre_push.git("config", "user.email", "fixture@example.invalid")
    pre_push.git("config", "user.name", "Fixture")
    pre_push.git("config", "commit.gpgsign", "false")
    pre_push.git("commit", "--allow-empty", "-qm", "base")
    base = pre_push.git("rev-parse", "HEAD").decode().strip()
    (tmp_path / "README.md").write_text("# Docs\n", encoding="utf-8")
    pre_push.git("add", "README.md")
    pre_push.git("commit", "-qm", "docs")
    docs = pre_push.git("rev-parse", "HEAD").decode().strip()
    assert pre_push.markdown_push([(docs, base)])

    (tmp_path / "app.py").write_text("enabled = True\n", encoding="utf-8")
    pre_push.git("add", "app.py")
    pre_push.git("commit", "-qm", "code")
    code = pre_push.git("rev-parse", "HEAD").decode().strip()
    assert not pre_push.markdown_push([(docs, base), (code, docs)])

    pre_push.git("rm", "app.py")
    pre_push.git("commit", "-qm", "remove code again")
    reverted = pre_push.git("rev-parse", "HEAD").decode().strip()
    assert not pre_push.markdown_push([(reverted, base)])
    files = pre_push.changed_files([(reverted, base)])
    assert any(b"app.py" in paths for paths in files.values())
    assert not pre_push.scoped_packages(files)
    monkeypatch.setattr(pre_push, "select_go_tests", lambda paths: sorted(paths))
    assert pre_push.scoped_packages({docs: {b"README.md", b"config/site.go"}}) == ["config/site.go"]

    with pytest.raises(subprocess.CalledProcessError):
        pre_push.markdown_push([(docs, "0" * 40)])

    (tmp_path / "README.md").write_text("<<<<<<< HEAD\n", encoding="utf-8")
    pre_push.git("add", "README.md")
    pre_push.git("commit", "-qm", "conflict marker")
    bad = pre_push.git("rev-parse", "HEAD").decode().strip()
    with pytest.raises((ValueError, subprocess.CalledProcessError)):
        pre_push.markdown_push([(bad, reverted)])


def test_agents_rules_require_full_gate():
    assert pre_push.ordinary_markdown(b"docs/README.md")
    assert not pre_push.ordinary_markdown(b"AGENTS.md")
    assert not pre_push.ordinary_markdown(b"docs/agents.MD")
    assert not pre_push.ordinary_markdown(b"docs/evidence/run.txt")

def test_go_scope_uses_reverse_linux_and_test_imports(tmp_path, monkeypatch):
    def package(name, **edges):
        return dict(Dir=str(tmp_path / "internal" / name), ImportPath="example/" + name, **edges)

    host = [package("controller"), package("listener", XTestImports=["example/controller"]), package("unrelated")]
    linux = [package("driver"), package("controller", Imports=["example/driver"])]
    monkeypatch.chdir(tmp_path)
    monkeypatch.setattr(push_go_scope, "go_packages", lambda goos=None: linux if goos else host)
    assert push_go_scope.select_go_tests({"internal/driver/run_linux.go"}) == [
        "example/controller", "example/listener",
    ]
    for paths in ({"AGENTS.md"}, {"go.mod"}, {"internal/gone/last.go"}, {"config/application.yml"}, {"internal/common/id.go"}):
        assert push_go_scope.select_go_tests(paths) == []



def test_push_passes_selected_packages_to_project_gate(monkeypatch):
    import io

    head, base = "1" * 40, "2" * 40
    monkeypatch.setattr("sys.stdin", io.StringIO(f"refs/heads/main {head} refs/heads/main {base}\n"))
    monkeypatch.setattr(pre_push, "changed_files", lambda updates: {head: {b"config/application.go"}})
    monkeypatch.setattr(pre_push, "git", lambda *args: head.encode() if args[0] == "rev-parse" else b"")
    monkeypatch.setattr(pre_push, "select_go_tests", lambda paths: ["example/config"])
    commands = []
    monkeypatch.setattr(pre_push.subprocess, "call", lambda command: commands.append(command) or 0)
    assert pre_push.main() == 0
    assert commands[0][-2:] == ["--test-package", "example/config"]
