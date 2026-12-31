import json
import os
import re
import subprocess
import sys
import tempfile
import threading
import unittest
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path
from unittest.mock import patch

from scripts import package_release
from scripts.check import delivery
from scripts.check.doc_anchors import ARCHIVE_HEADING, validate, validate_manual


class DeliveryTests(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        self.identity = root / "identity.json"
        self.record = root / "delivery.json"
        self.candidate = {
            "project": "yxqdlkaf-experiment-platform",
            "architecture": "x86_64",
            "source_commit": "a" * 40,
            "sha256": "b" * 64,
            "catalog_sha256": "c" * 64,
        }
        self.identity.write_text(json.dumps(self.candidate), encoding="utf-8")
        (root / "run.txt").write_text("fixture", encoding="utf-8")
        self.checks = {
            key: {
                "status": "passed",
                "environment": "test",
                "schema": "007",
                "tool": "v1",
                "scope": "real" if key in delivery.FIELD_RUNS else "candidate",
                "evidence": "run.txt",
            }
            for key in delivery.REQUIRED
        }

    def check(self):
        payload = {"candidate": self.candidate, "checks": self.checks}
        self.record.write_text(json.dumps(payload), encoding="utf-8")
        return delivery.check_delivery(self.identity, self.record)

    def test_first_release_without_deferred_data_track(self):
        self.assertNotIn("T13", self.checks)
        self.assertEqual(self.check(), [])
        for key in ("T11.load", "T11.samples", "T12", "T14", "monitor", "mcp", "compare"):
            with self.subTest(key=key):
                item = self.checks.pop(key)
                self.assertEqual(self.check(), [f"{key}: missing or not passed"])
                self.checks[key] = item

    def test_no_substitution_or_ambiguous_record(self):
        for key in ("T11.load", "T11.samples", "T12", "T14"):
            self.checks[key]["scope"] = "candidate"
        self.assertEqual(len(self.check()), 4)
        self.record.write_text('{"checks": {}, "checks": {}}', encoding="utf-8")
        with self.assertRaisesRegex(ValueError, "duplicate"):
            delivery.check_delivery(self.identity, self.record)

    def test_same_commit_different_binary_or_catalog(self):
        for key in ("sha256", "catalog_sha256"):
            with patch.dict(self.candidate, {key: "d" * 64}):
                self.assertIn("mismatched", self.check()[0])

    def test_identity_and_index_cannot_be_evidence_even_by_alias(self):
        self.assertEqual(self.check(), [])
        for source in (self.identity, self.record):
            link = source.with_suffix(".alias")
            os.link(source, link)
            for path in (source, link):
                with self.subTest(path=path.name):
                    self.checks["T12"]["evidence"] = path.name
                    self.assertEqual(self.check(), ["T12: missing local evidence"])

    def test_reject_conflicting_candidate_on_one_result(self):
        for key in ("sha256", "catalog_sha256", "source_commit", "project", "architecture", "candidate"):
            with self.subTest(field=key), patch.dict(self.checks["T14"], {key: "other"}):
                self.assertEqual(self.check(), ["T14: conflicting candidate identity"])

    def test_reject_conflicting_candidate_on_optional_result(self):
        # Extra checks do not become mandatory release gates.
        extra = {"status": "deferred", "candidate": self.candidate}
        self.checks["T13"] = extra
        self.assertEqual(self.check(), [])
        for field in ("candidate", "sha256", "catalog_sha256"):
            with self.subTest(field=field), patch.dict(extra, {field: "other"}):
                self.assertEqual(self.check(), ["T13: conflicting candidate identity"])

    def test_read_only_cli_exit_codes(self):
        def run(expected):
            before = {p.name: p.read_bytes() for p in self.record.parent.iterdir()}
            proc = subprocess.run(
                [sys.executable, "-B", delivery.__file__, self.identity, self.record],
                capture_output=True, timeout=10, check=False,
            )
            self.assertEqual(proc.returncode, expected, proc.stderr)
            after = {p.name: p.read_bytes() for p in self.record.parent.iterdir()}
            self.assertEqual(after, before)

        self.check()
        run(0)
        self.checks["T11.samples"]["evidence"] = self.record.name
        self.check()
        run(1)
        self.record.write_bytes(b"{")
        run(2)

    def test_evidence_requires_content_after_bom_and_unicode_whitespace(self):
        proof = self.record.with_name("proof")
        self.checks["T12"]["evidence"] = proof.name
        blank = ("\ufeff" + "\u3000\u00a0" * 5000).encode()
        for data in (blank[:3], blank):
            proof.write_bytes(data)
            self.assertEqual(self.check(), ["T12: missing local evidence"])
        for data in (blank + "已核对".encode(), b"\x89PNG\r\n\x1a\n"):
            proof.write_bytes(data)
            self.assertEqual(self.check(), [])

    def test_missing_empty_or_external_evidence(self):
        self.record.with_name("empty").touch()
        self.record.with_name("blank").write_bytes(b" \r\n" * 3000)
        for path in ("missing", "empty", "blank", "../run.txt", str(self.identity)):
            self.checks["T12"]["evidence"] = path
            self.assertEqual(self.check(), ["T12: missing local evidence"])


class ManualAnchorTests(unittest.TestCase):
    def test_archive_boundary_is_unique_and_ignores_fenced_examples(self):
        heading = ARCHIVE_HEADING
        self.assertEqual(validate_manual("# Manual"), (["missing archive heading"], 0))
        self.assertEqual(
            validate_manual(f"{heading}\narchived\n{heading}"),
            (["duplicate archive heading at lines [1, 3]"], 0),
        )
        text = f"```md\n{heading}\n```\n[current](#missing)\n{heading}\n[old](#gone)"
        self.assertEqual(
            validate_manual(text), (["line 4: missing anchor #missing"], 1)
        )

    def test_headings_explicit_anchors_and_fenced_examples(self):
        errors, count = validate(
            "# 文档标题\n<a id='contract'></a>\n"
            "[标题](#文档标题) [合同](#contract) [合同](#contract)\n"
            "## 调用 `start`\n[启动](#调用-start)\n"
            "```md\n[example](#not-an-anchor)\n```\n"
        )
        self.assertEqual(errors, [])
        self.assertEqual(count, 4)

    def test_rejects_missing_and_duplicate_anchors(self):
        errors, _ = validate('<a id="same"></a>\n<a id="same"></a>\n[old](#gone)\n')
        self.assertEqual(
            errors, ["duplicate explicit anchor #same", "line 3: missing anchor #gone"]
        )


class ReleaseProjectTests(unittest.TestCase):
    def test_candidate_proxy_policy(self):
        project = {"INFRA_RELEASE_PROJECT_ID": package_release.PROJECT_ID}
        for proxy in ("", "off", "file:///run/infra-modules", "https://site.invalid"):
            with (
                self.subTest(proxy=proxy),
                patch.dict(os.environ, {**project, "GOPROXY": proxy}, clear=True),
            ):
                env = package_release.build_environment("amd64")
                if proxy:
                    self.assertEqual(env["GOPROXY"], proxy)
                else:
                    self.assertEqual(
                        env["GOPROXY"],
                        "https://goproxy.cn|https://proxy.golang.org|direct",
                    )
                    self.assertTrue(env["GOVCS"].startswith("github.com/DADAFSAF:off,"))
                    self.assertIn("github.com/DADAFSAF", env["GONOPROXY"])
                    self.assertIn("github.com/DADAFSAF", env["GONOSUMDB"])
                self.assertNotIn("GOSUMDB", env)

    def test_local_release_keeps_user_go_settings(self):
        with patch.dict(os.environ, {}, clear=True):
            env = package_release.build_environment("arm64")
        self.assertNotIn("GOPROXY", env)
        self.assertNotIn("GOENV", env)

    def test_default_manifest_matches_deployment_project(self):
        deployment = (package_release.ROOT / "infra-deploy.yml").read_text(
            encoding="utf-8"
        )
        declared = re.search(r"^project_id:\s*(\S+)\s*$", deployment, re.MULTILINE)
        self.assertIsNotNone(declared)

        def build_binary(command, **options):
            Path(command[command.index("-o") + 1]).write_bytes(b"test binary")

        with (
            tempfile.TemporaryDirectory() as directory,
            patch.dict(os.environ, {}, clear=True),
            patch.object(package_release, "ROOT", Path(directory)),
            patch.object(
                package_release,
                "git",
                side_effect=lambda op, *_: "abc123" if op == "rev-parse" else "",
            ),
            patch.object(package_release.shutil, "which", return_value="go"),
            patch.object(package_release.subprocess, "run", side_effect=build_binary),
        ):
            artifact = package_release.build("amd64")
            manifest = json.loads(
                artifact.with_suffix(".json").read_text(encoding="utf-8")
            )
        self.assertEqual(manifest["project"], declared[1])
        self.assertEqual(artifact.name, f"{declared[1]}-abc123-linux-amd64")

    def test_rejects_wrong_project_before_build(self):
        with (
            patch.dict(os.environ, {"INFRA_RELEASE_PROJECT_ID": "experiment-platform"}),
            self.assertRaisesRegex(ValueError, "^release_project_id_invalid$"),
        ):
            package_release.build("amd64")


class ReleaseCacheTests(unittest.TestCase):
    def setUp(self):
        root = Path(self.enterContext(tempfile.TemporaryDirectory()))
        self.enterContext(patch.dict(os.environ, {}, clear=True))
        self.enterContext(patch.object(package_release, "ROOT", root))
        self.enterContext(
            patch.object(package_release.shutil, "which", return_value="go")
        )
        self.git = self.enterContext(
            patch.object(package_release, "git", side_effect=self.revision)
        )
        self.compile = self.enterContext(
            patch.object(
                package_release.subprocess, "run", side_effect=self.write_binary
            )
        )

    @staticmethod
    def revision(op, *_):
        return "a" * 40 if op == "rev-parse" else ""

    @staticmethod
    def write_binary(command, **options):
        Path(command[command.index("-o") + 1]).write_bytes(b"test binary")

    def test_cache_rechecks_entire_manifest(self):
        binary = package_release.build("amd64")
        path = binary.with_suffix(".json")
        original = path.read_text(encoding="utf-8")
        without_time = json.loads(original)
        del without_time["built_at"]
        for name, body in {
            "missing_time": json.dumps(without_time),
            "bad_time": json.dumps({**without_time, "built_at": "broken"}),
            "local_time": json.dumps(
                {**without_time, "built_at": "2026-01-01T00:00:00"}
            ),
            "unknown": '{"extra":0,' + original[1:],
            "overwritten": '{"project":"other",' + original[1:],
            "nested": original.replace('"os":', '"os":"other","os":'),
            "null": "null",
            "oversized": original + " " * 65536,
        }.items():
            with self.subTest(name):
                path.write_text(body, encoding="utf-8")
                with self.assertRaisesRegex(ValueError, "existing_release_invalid"):
                    package_release.build("amd64")
                self.assertEqual(path.read_text(encoding="utf-8"), body)
        path.write_text(original, encoding="utf-8")
        self.assertEqual(package_release.build("amd64"), binary)
        self.compile.assert_called_once()

    def test_incomplete_cache_does_not_overwrite_or_rebuild(self):
        binary = package_release.build("amd64")
        path = binary.with_suffix(".json")
        binary.unlink()
        prior = path.read_bytes()
        with self.assertRaisesRegex(ValueError, "existing_release_invalid"):
            package_release.build("amd64")
        self.assertEqual(path.read_bytes(), prior)
        self.assertFalse(binary.exists())
        self.compile.assert_called_once()

    def test_cached_build_rechecks_source(self):
        package_release.build("arm64")
        self.git.side_effect = ["", "a" * 40, "b" * 40, ""]
        with self.assertRaisesRegex(ValueError, "release_source_changed"):
            package_release.build("arm64")
        self.compile.assert_called_once()

    def test_contention_cannot_replace_first_build(self):
        started = threading.Event()
        resume = threading.Event()

        def pause(command, **options):
            if not started.is_set():
                started.set()
                if not resume.wait(10):
                    raise TimeoutError
            self.write_binary(command, **options)

        self.compile.side_effect = pause
        with ThreadPoolExecutor(max_workers=1) as pool:
            first = pool.submit(package_release.build, "amd64")
            try:
                self.assertTrue(started.wait(5))
                with self.assertRaisesRegex(ValueError, "release_build_in_progress"):
                    package_release.build("amd64")
            finally:
                resume.set()
            artifact = first.result(timeout=10)
        self.assertEqual(package_release.build("amd64"), artifact)
        self.compile.assert_called_once()

    def test_interrupted_pair_publication_can_retry(self):
        link = os.link

        def interrupt(src, dst):
            if src.name == "app":
                raise InterruptedError
            link(src, dst)

        with (
            patch.object(package_release.os, "link", side_effect=interrupt),
            self.assertRaises(InterruptedError),
        ):
            package_release.build("amd64")
        artifact = package_release.build("amd64")
        self.assertTrue(artifact.is_file())
        self.assertEqual(package_release.build("amd64"), artifact)

    def test_interrupted_or_timed_out_build_can_retry(self):
        for failure in (KeyboardInterrupt(), subprocess.TimeoutExpired("go", 5)):
            self.compile.side_effect = failure
            with self.assertRaises(type(failure)):
                package_release.build("amd64")
        self.compile.side_effect = self.write_binary
        artifact = package_release.build("amd64")
        self.assertEqual(package_release.build("amd64"), artifact)
        self.assertEqual(self.compile.call_count, 3)


if __name__ == "__main__":
    unittest.main()
