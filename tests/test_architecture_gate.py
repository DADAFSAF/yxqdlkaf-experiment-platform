"""Negative tests for the repository gate itself. No checkout is modified."""
import contextlib
import io
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest
from unittest.mock import Mock, patch

from scripts.check import architecture as guard
from scripts.check import project


class ArchitectureGateTests(unittest.TestCase):
    def setUp(self):
        self.enterContext(contextlib.redirect_stdout(io.StringIO()))

    def test_restore_gate_requires_actual_platform_passes(self):
        package = "github.com/DADAFSAF/yxqdlkaf-experiment-platform/cmd/platform"
        events = [
            {"Package": package, "Test": case, "Action": "pass"}
            for case in sorted(project.RESTORE_CASES)
        ]

        def status(items, code=0):
            output = "\n".join(json.dumps(event) for event in items)
            with contextlib.redirect_stderr(io.StringIO()):
                return project.require_restore_results(io.StringIO(output), code)

        self.assertEqual(status(events), 0)
        self.assertEqual(status(events, 1), 1)
        self.assertEqual(status(events[1:]), 1)
        self.assertEqual(status([dict(events[0], Action="skip"), *events[1:]]), 1)
        self.assertEqual(status([dict(events[0], Package="other"), *events[1:]]), 1)

    def test_shared_sources_are_required_even_when_baseline_has_the_test(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            old = root / "base" / "internal" / "runtime"
            new = root / "internal" / "runtime"
            old.mkdir(parents=True)
            new.mkdir(parents=True)
            (old / "contract_test.go").write_text("func TestProof() {}", encoding="utf-8")
            (old / "helper_test.go").write_text("old helper", encoding="utf-8")
            (new / "helper_test.go").write_text("new helper", encoding="utf-8")
            with (
                patch.object(guard, "ROOT", root),
                patch.object(guard, "CONTRACTS", {"runtime": {"TestProof"}}),
                patch.object(guard, "contract_facts", return_value=["ok"]) as run,
            ):
                self.assertEqual(guard.replay_contracts(root / "base", ["ok"]), 1)
                run.assert_not_called()
                source = "func TestProof() { check() }"
                (new / "contract_test.go").write_text(source, encoding="utf-8")
                self.assertEqual(guard.replay_contracts(root / "base", ["ok"]), 0)
                self.assertEqual((old / "contract_test.go").read_text(), source)
                self.assertEqual((old / "helper_test.go").read_text(), "old helper")

    def test_harness_replay_changes_only_the_import(self):
        with tempfile.TemporaryDirectory() as tmp:
            folder = Path(tmp) / "executor"
            folder.mkdir()
            source = Path(tmp) / "harness_http_test.go"
            fixture = folder / "harness_http_fixture_test.go"
            current = b'harness "github.com/DADAFSAF/yxqdlkaf-sdk/harness-sdk/go"'
            legacy = b'harness "github.com/DADAFSAF/yxqdlkaf-agent-harness/clients/go"'
            assertion = b'\r\n)\r\nfunc TestProof() { check() }'
            source.write_bytes(b'import (\r\n\t' + current + assertion)
            fixture.write_bytes(legacy)
            self.assertEqual(guard.contract_source(source, folder), b'import (\r\n\t' + legacy + assertion)
            fixture.write_bytes(current)
            self.assertEqual(guard.contract_source(source, folder), source.read_bytes())

    def test_missing_base_does_not_skip_candidate(self):
        run = Mock(return_value=subprocess.CompletedProcess([], 0))
        with (
            patch.object(os, "environ", {"PG_ARCH_BASE": "missing", "PG_ARCH_HEAD": "WORKTREE"}),
            patch.object(guard, "contract_facts", return_value=["observed"]),
            patch.object(guard, "git", side_effect=subprocess.CalledProcessError(1, "git")),
        ):
            self.assertEqual(guard.architecture(run), 1)
        run.assert_called_once_with(["go", "run", "./tests/architecture"])

    def test_missing_runtime_cannot_pass_baseline_comparison(self):
        with tempfile.TemporaryDirectory() as folder:
            self.assertEqual(guard.replay_contracts(Path(folder), [guard.EXPECTED_RECEIPT]), 1)

    def test_same_commit_is_not_a_baseline(self):
        with (
            patch.object(os, "environ", {"PG_ARCH_BASE": "a", "PG_ARCH_HEAD": "a"}),
            patch.object(guard, "contract_facts", return_value=["observed"]),
            patch.object(guard, "git", side_effect=[b"a", b"a", b""]),
        ):
            self.assertEqual(guard.architecture(Mock()), 1)

    def test_weakened_rule_does_not_hide_old_rejection(self):
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / guard.CHECKER
            path.mkdir(parents=True)
            (path / "main.go").write_text("package main", encoding="utf-8")
            for codes in ((1, 0), (0, 1, 0), (0, 0, 1)):
                run = Mock(side_effect=[subprocess.CompletedProcess([], code) for code in codes])
                self.assertEqual(guard.replay_rules(Path(d), run), 1)
                self.assertEqual(run.call_count, len(codes))
                self.assertEqual(run.call_args_list[0].kwargs["cwd"], Path(d))
                if not codes[0]:
                    self.assertEqual(run.call_args_list[1].kwargs["cwd"], guard.ROOT)

    def test_missing_skipped_or_failed_contract_rejected(self):
        case = "TestArchitectureReceiptLoss"
        event = {"Package": "internal/runtime", "Test": case}
        for action, evidence in (("skip", guard.EXPECTED_RECEIPT), ("fail", guard.EXPECTED_RECEIPT),
                                 ("run", guard.EXPECTED_RECEIPT), ("pass", "sends=1"),
                                 ("pass", guard.EXPECTED_RECEIPT)):
            data = [dict(event, Action="output", Output="ARCH_FACT " + evidence),
                    dict(event, Action=action)]
            result = subprocess.CompletedProcess([], 0, stdout="\n".join(map(json.dumps, data)))
            with (
                patch.object(guard, "CONTRACTS", {"runtime": {case}}),
                patch.object(subprocess, "run", return_value=result),
            ):
                facts = guard.contract_facts(guard.ROOT, "fixture")
                valid = action == "pass" and evidence == guard.EXPECTED_RECEIPT
                self.assertEqual(facts, [evidence] if valid else None)
