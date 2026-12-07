"""Verify push routing against actual commit histories."""

import subprocess
from pathlib import Path

import pytest

from scripts import pre_push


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
    with pytest.raises(subprocess.CalledProcessError):
        pre_push.markdown_push([(docs, "0" * 40)])

    (tmp_path / "README.md").write_text("<<<<<<< HEAD\n", encoding="utf-8")
    pre_push.git("add", "README.md")
    pre_push.git("commit", "-qm", "conflict marker")
    bad = pre_push.git("rev-parse", "HEAD").decode().strip()
    with pytest.raises((ValueError, subprocess.CalledProcessError)):
        pre_push.markdown_push([(bad, reverted)])
