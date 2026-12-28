"""Read-only V3 first-release evidence check. Never changes intake or runs tools."""

import argparse
import json
import re
import sys
from pathlib import Path

FIELD_RUNS = ("T11.load", "T11.samples", "T12", "T14")
REQUIRED = (
    *(f"T{i:02}" for i in range(1, 11)),
    *FIELD_RUNS,
    "console",
    "cli",
    "api",
    "mcp",
    "monitor",
    "record",
    "replay",
    "generate",
    "load",
    "fault",
    "compare",
)


def unique_object(pairs: list[tuple[str, object]]) -> dict[str, object]:
    result = {}
    for name, value in pairs:
        if name in result:
            raise ValueError("duplicate JSON field")
        result[name] = value
    return result


def load_record(path: Path) -> dict[str, object]:
    value = json.loads(
        path.read_text(encoding="utf-8"), object_pairs_hook=unique_object
    )
    if not isinstance(value, dict):
        raise TypeError("expected a JSON object")
    return value


def valid_candidate(candidate: dict[str, object]) -> bool:
    hashes = {"source_commit": 40, "sha256": 64, "catalog_sha256": 64}
    return (
        candidate.keys() == {"project", "architecture", *hashes}
        and candidate["project"] == "yxqdlkaf-experiment-platform"
        and candidate["architecture"] in ("x86_64", "aarch64")
        and all(
            isinstance(candidate[k], str)
            and re.fullmatch(rf"[0-9a-f]{{{length}}}", str(candidate[k]))
            for k, length in hashes.items()
        )
    )


def evidence_present(identity: Path, delivery: Path, location: object) -> bool:
    if not isinstance(location, str) or not location.strip():
        return False
    relative = Path(location)
    if relative.anchor or ".." in relative.parts:
        return False
    try:
        root = delivery.parent
        path = (root / relative).resolve(strict=True)
        if not path.is_relative_to(root) or not path.is_file():
            return False
        if path.samefile(identity) or path.samefile(delivery):
            return False
        # Ignore the UTF-8 signature and Unicode whitespace, but keep binary evidence.
        with path.open("r", encoding="utf-8-sig", errors="surrogateescape") as stream:
            return any(chunk.strip() for chunk in iter(lambda: stream.read(8192), ""))
    except (OSError, RuntimeError, ValueError):
        return False


def check_delivery(identity: Path, delivery: Path) -> list[str]:
    candidate = load_record(identity)
    record = load_record(delivery)
    if not valid_candidate(candidate) or record.get("candidate") != candidate:
        return ["candidate identity missing, invalid or mismatched"]
    checks = record.get("checks")
    if not isinstance(checks, dict):
        return ["missing checks"]
    errors = []
    delivery = delivery.resolve(strict=True)
    # Optional checks share the same candidate, even when deferred.
    for name, item in checks.items():
        if isinstance(item, dict) and (
            item.get("candidate", candidate) != candidate
            or any(item.get(key, value) != value for key, value in candidate.items())
        ):
            errors.append(f"{name}: conflicting candidate identity")
    for name in REQUIRED:
        item = checks.get(name)
        if not isinstance(item, dict) or item.get("status") != "passed":
            errors.append(f"{name}: missing or not passed")
            continue
        if item.get("scope") != "real" and (
            name in FIELD_RUNS or item.get("scope") != "candidate"
        ):
            errors.append(f"{name}: insufficient verification scope")
        for key in ("environment", "schema", "tool"):
            value = item.get(key)
            if not isinstance(value, str) or not value.strip():
                errors.append(f"{name}: missing {key}")
        if not evidence_present(identity, delivery, item.get("evidence")):
            errors.append(f"{name}: missing local evidence")
    return errors


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("identity", type=Path)
    parser.add_argument("delivery", type=Path)
    args = parser.parse_args()
    try:
        errors = check_delivery(args.identity, args.delivery)
    except (OSError, ValueError, TypeError, RecursionError) as exc:
        print(f"Invalid delivery input: {exc}", file=sys.stderr)
        return 2
    if errors:
        print("\n".join(errors), file=sys.stderr)
        return 1
    print("Evidence index complete. Review the evidence before opening intake.")
    return 0


if __name__ == "__main__":
    sys.exit(main())
