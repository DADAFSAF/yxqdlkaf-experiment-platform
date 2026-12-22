import json
import os
import re
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

from scripts import package_release
from scripts.check.doc_anchors import validate


class ManualAnchorTests(unittest.TestCase):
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
        self.assertEqual(errors, ["duplicate explicit anchor #same", "line 3: missing anchor #gone"])


class ReleaseProjectTests(unittest.TestCase):
    def test_default_manifest_matches_deployment_project(self):
        deployment = (package_release.ROOT / "infra-deploy.yml").read_text(encoding="utf-8")
        declared = re.search(r"^project_id:\s*(\S+)\s*$", deployment, re.MULTILINE)
        self.assertIsNotNone(declared)

        def build_binary(command, **options):
            Path(command[command.index("-o") + 1]).write_bytes(b"test binary")

        with tempfile.TemporaryDirectory() as directory:
            with (
                patch.dict(os.environ, {}, clear=True),
                patch.object(package_release, "ROOT", Path(directory)),
                patch.object(package_release, "git", side_effect=lambda op, *_: "abc123" if op == "rev-parse" else ""),
                patch.object(package_release.shutil, "which", return_value="go"),
                patch.object(package_release.subprocess, "run", side_effect=build_binary),
            ):
                artifact = package_release.build("amd64")
                manifest = json.loads(artifact.with_suffix(".json").read_text(encoding="utf-8"))
        self.assertEqual(manifest["project"], declared[1])
        self.assertEqual(artifact.name, f"{declared[1]}-abc123-linux-amd64")

    def test_rejects_wrong_project_before_build(self):
        with patch.dict(os.environ, {"INFRA_RELEASE_PROJECT_ID": "experiment-platform"}):
            with self.assertRaisesRegex(ValueError, "^release_project_id_invalid$"):
                package_release.build("amd64")


if __name__ == "__main__":
    unittest.main()
