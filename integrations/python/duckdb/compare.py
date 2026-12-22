# /// script
# requires-python = ">=3.11"
# dependencies = ["duckdb==1.4.4"]
# ///

"""Compare two bounded project JSONL samples using DuckDB key counts."""

import argparse
import json
from decimal import Decimal
from pathlib import Path

import duckdb

MAX_BYTES = 16 * 1024 * 1024
MAX_ROWS = 10_000
KEY_COUNTS = """
WITH lhs AS (
  SELECT business_key, count(*) AS n, min(line) AS first_line
  FROM left_rows GROUP BY business_key
), rhs AS (
  SELECT business_key, count(*) AS n, min(line) AS first_line
  FROM right_rows GROUP BY business_key
)
SELECT business_key, coalesce(lhs.n, 0), coalesce(rhs.n, 0),
       lhs.first_line, rhs.first_line
FROM lhs FULL JOIN rhs USING (business_key)
ORDER BY business_key
"""


def unique_object(pairs):
    result = {}
    for key, value in pairs:
        if key in result:
            raise ValueError(f"repeated JSON property {key!r}")
        result[key] = value
    return result


def reject_constant(value):
    raise ValueError(f"invalid JSON constant {value}")


def parse_json(data):
    return json.loads(
        data,
        object_pairs_hook=unique_object,
        parse_float=Decimal,
        parse_constant=reject_constant,
    )


def columns(mapping, side):
    return [entry[side] for entry in mapping]


def validate_mapping(keys, fields):
    if not isinstance(keys, list) or not keys or not isinstance(fields, list):
        raise ValueError("keys must be nonempty and fields must be a list")
    for mapping in (keys, fields):
        for entry in mapping:
            if not isinstance(entry, dict) or any(
                type(entry.get(side)) is not str or not entry[side]
                for side in ("left", "right")
            ):
                raise ValueError("each mapping requires two field names")
        for side in ("left", "right"):
            names = columns(mapping, side)
            if len(set(names)) != len(names):
                raise ValueError(f"repeated {side} field mapping")
    if any(entry.get("type") not in ("string", "integer") for entry in keys):
        raise ValueError("key type must be string or integer")


def read_rows(path, side, keys):
    rows, indexed, invalid = {}, [], []
    with path.open("rb") as source:
        content = source.read(MAX_BYTES + 1)
    if len(content) > MAX_BYTES:
        raise ValueError(f"{side} sample exceeds the byte limit")
    for line, raw in enumerate(content.split(b"\n"), 1):
        if not raw.strip():
            continue
        if len(rows) >= MAX_ROWS:
            raise ValueError(f"{side} sample exceeds the row limit")
        row = parse_json(raw)
        if not isinstance(row, dict):
            raise TypeError(f"{side} line {line} is not a JSON object")
        rows[line] = row
        key = [row.get(entry[side]) for entry in keys]
        if any(
            type(value) is not (str if entry["type"] == "string" else int)
            or value == ""
            for entry, value in zip(keys, key)
        ):
            invalid.append(line)
        else:
            indexed.append((json.dumps(key, ensure_ascii=True), line))
    return rows, indexed, invalid


def same_value(left, right):
    """Preserve JSON types, including false versus zero."""
    if type(left) is not type(right):
        return False
    if isinstance(left, dict):
        return left.keys() == right.keys() and all(
            same_value(value, right[key]) for key, value in left.items()
        )
    if isinstance(left, list):
        return len(left) == len(right) and all(
            same_value(a, b) for a, b in zip(left, right)
        )
    return left == right


def compare(left, right, keys, fields):
    validate_mapping(keys, fields)
    lhs, left_index, left_invalid = read_rows(left, "left", keys)
    rhs, right_index, right_invalid = read_rows(right, "right", keys)
    summary = dict.fromkeys(
        (
            "missing_keys",
            "extra_keys",
            "pending_keys",
            "left_duplicate_keys",
            "right_duplicate_keys",
            "left_extra_duplicate_rows",
            "right_extra_duplicate_rows",
            "field_difference_keys",
            "field_difference_items",
            "field_compared_keys",
        ),
        0,
    )
    details = []
    with duckdb.connect(":memory:") as db:
        db.execute("CREATE TABLE left_rows (business_key VARCHAR, line INTEGER)")
        db.execute("CREATE TABLE right_rows (business_key VARCHAR, line INTEGER)")
        if left_index:
            db.executemany("INSERT INTO left_rows VALUES (?, ?)", left_index)
        if right_index:
            db.executemany("INSERT INTO right_rows VALUES (?, ?)", right_index)
        counts = db.execute(KEY_COUNTS).fetchall()
    absent = object()
    for key, nl, nr, ll, rl in counts:
        # Return integer identifiers as strings so JSON clients keep all digits.
        detail = {
            "key": [str(component) for component in json.loads(key)],
            "left_rows": nl,
            "right_rows": nr,
        }
        for side, count in (("left", nl), ("right", nr)):
            if count > 1:
                summary[f"{side}_duplicate_keys"] += 1
                summary[f"{side}_extra_duplicate_rows"] += count - 1
        if not nl or not nr:
            if (not nl and left_invalid) or (not nr and right_invalid):
                kind = "pending"
            else:
                kind = "missing" if nl else "extra"
            detail["presence"] = kind
            summary[f"{kind}_keys"] += 1
        if nl == nr == 1:
            summary["field_compared_keys"] += 1
            changed = [
                entry
                for entry in fields
                if not same_value(
                    lhs[ll].get(entry["left"], absent),
                    rhs[rl].get(entry["right"], absent),
                )
            ]
            if not changed:
                continue
            detail.update(left_line=ll, right_line=rl, changed_fields=changed)
            summary["field_difference_keys"] += 1
            summary["field_difference_items"] += len(changed)
        details.append(detail)
    return {
        "summary": {
            **summary,
            "left_rows": len(lhs),
            "right_rows": len(rhs),
            "left_invalid_key_rows": len(left_invalid),
            "right_invalid_key_rows": len(right_invalid),
        },
        "key_mapping": keys,
        "invalid_key_lines": {"left": left_invalid, "right": right_invalid},
        "differences": details,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for name in ("left", "right", "mapping"):
        parser.add_argument(name, type=Path)
    parser.add_argument("--output", type=Path)
    args = parser.parse_args()
    if duckdb.__version__ != "1.4.4":
        raise ValueError("unexpected DuckDB version")
    with args.mapping.open("rb") as source:
        data = source.read(65_537)
    if len(data) > 65_536:
        raise ValueError("mapping exceeds the byte limit")
    mapping = parse_json(data)
    result = compare(args.left, args.right, mapping["keys"], mapping.get("fields", []))
    if args.output is None:
        print(json.dumps(result, ensure_ascii=True, allow_nan=False))
    else:
        with args.output.open("x", encoding="utf8") as output:
            json.dump(result, output, ensure_ascii=True, allow_nan=False)


if __name__ == "__main__":
    main()
