import json
import subprocess
import sys
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory


class CompareCLI(unittest.TestCase):
    def run_comparison(self, lhs, rhs, keys, fields=()):
        with TemporaryDirectory() as root:
            left, right, mapping = (
                Path(root, name) for name in ("left", "right", "map")
            )
            for path, records in ((left, lhs), (right, rhs)):
                path.write_text(
                    "".join(json.dumps(row) + "\n" for row in records),
                    encoding="utf8",
                )
            mapping.write_text(
                json.dumps({"keys": keys, "fields": fields}), encoding="utf8"
            )
            output = Path(root, "comparison.json")
            run = subprocess.run(
                [
                    sys.executable,
                    str(Path(__file__).with_name("compare.py")),
                    str(left),
                    str(right),
                    str(mapping),
                    "--output",
                    str(output),
                ],
                capture_output=True,
                check=True,
                timeout=20,
            )
            self.assertEqual(run.stdout, b"")
            return json.loads(output.read_text(encoding="utf8"))

    def test_equal_totals_with_missing_and_duplicate(self):
        result = self.run_comparison(
            [{"id": key} for key in "ABC"],
            [{"key": key} for key in "ACC"],
            [{"left": "id", "right": "key", "type": "string"}],
        )
        self.assertEqual(result["summary"]["missing_keys"], 1)
        self.assertEqual(result["summary"]["right_duplicate_keys"], 1)
        self.assertEqual(result["summary"]["right_extra_duplicate_rows"], 1)
        self.assertEqual(
            result["differences"],
            [
                {"key": ["B"], "left_rows": 1, "right_rows": 0, "presence": "missing"},
                {"key": ["C"], "left_rows": 1, "right_rows": 2},
            ],
        )

    def test_composite_keys_and_invalid_actual_row(self):
        result = self.run_comparison(
            [
                {"id": "001", "seq": 9007199254740992},
                {"id": "1", "seq": 9007199254740993},
            ],
            [{"id": "001", "seq": None}, {"id": "1", "seq": 9007199254740992}],
            [
                {"left": "id", "right": "id", "type": "string"},
                {"left": "seq", "right": "seq", "type": "integer"},
            ],
        )
        self.assertEqual(result["summary"]["pending_keys"], 2)
        self.assertEqual(result["summary"]["missing_keys"], 0)
        self.assertEqual(result["summary"]["extra_keys"], 1)
        self.assertEqual(result["invalid_key_lines"], {"left": [], "right": [1]})
        self.assertIn(
            ["001", "9007199254740992"], [d["key"] for d in result["differences"]]
        )
        self.assertIn(
            ["1", "9007199254740993"], [d["key"] for d in result["differences"]]
        )

    def test_only_singletons_compare_fields_with_json_types(self):
        result = self.run_comparison(
            [
                {"id": "0", "flag": False},
                {"id": "1"},
                {"id": "1"},
                {"id": "2", "v": ""},
            ],
            [
                {"id": "0", "flag": 0, "alias": None},
                {"id": "1"},
                {"id": "1"},
                {"id": "1"},
                {"id": "2", "alias": 0},
            ],
            [{"left": "id", "right": "id", "type": "string"}],
            [{"left": "flag", "right": "flag"}, {"left": "v", "right": "alias"}],
        )
        summary = result["summary"]
        self.assertEqual(summary["field_compared_keys"], 2)
        self.assertEqual(summary["field_difference_keys"], 2)
        self.assertEqual(summary["field_difference_items"], 3)
        self.assertEqual(summary["left_extra_duplicate_rows"], 1)
        self.assertEqual(summary["right_extra_duplicate_rows"], 2)
        self.assertEqual(
            result["differences"][1], {"key": ["1"], "left_rows": 2, "right_rows": 3}
        )


if __name__ == "__main__":
    unittest.main()
