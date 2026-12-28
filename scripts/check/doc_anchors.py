"""Check same-page links in the V3 manual's maintained sections."""

import re
import sys
from collections import Counter
from pathlib import Path
from urllib.parse import unquote


ROOT = Path(__file__).resolve().parents[2]
MANUAL = ROOT / "docs/planning/proving-ground-v3-implementation.md"
ARCHIVE_HEADING = "## 上一轮讨论原文"


def prose_lines(text):
    fence = None
    for number, line in enumerate(text.splitlines(), 1):
        match = re.match(r"^ {0,3}(`{3,}|~{3,})(.*)$", line)
        if fence:
            if match and match[1][0] == fence[0] and len(match[1]) >= len(fence) and not match[2].strip():
                fence = None
            continue
        if match:
            fence = match[1]
            continue
        yield number, line


def validate(text):
    lines = list(prose_lines(text))
    explicit = Counter()
    headings = set()
    links = []
    for number, line in lines:
        explicit.update(re.findall(r'<a\b[^>]*\bid=["\']([^"\']+)["\']', line))
        heading = re.match(r"^ {0,3}#{1,6}\s+(.+?)\s*#*\s*$", line)
        if heading:
            base = re.sub(r"[^\w\- ]", "", heading[1].lower()).replace(" ", "-")
            slug = base
            suffix = 1
            while slug in headings:
                slug = f"{base}-{suffix}"
                suffix += 1
            headings.add(slug)
        link_text = re.sub(r"(`+).*?\1", "", line)
        links.extend(
            (number, unquote(target))
            for target in re.findall(r"(?<!!)\[[^\[\]\n]*\]\(#([^\s)]+)\)", link_text)
        )
    errors = [f"duplicate explicit anchor #{anchor}" for anchor, count in explicit.items() if count > 1]
    errors.extend(
        f"line {number}: missing anchor #{target}"
        for number, target in links
        if target not in explicit and target not in headings
    )
    return errors, len(links)


def validate_manual(text):
    # A repeated suffix used to disappear behind the first archive boundary.
    boundaries = [number for number, line in prose_lines(text) if line.rstrip() == ARCHIVE_HEADING]
    if not boundaries:
        return ["missing archive heading"], 0
    if len(boundaries) != 1:
        return [f"duplicate archive heading at lines {boundaries}"], 0
    maintained = "\n".join(text.splitlines()[: boundaries[0]])
    return validate(maintained)


def main():
    errors, count = validate_manual(MANUAL.read_text(encoding="utf-8-sig"))
    for error in errors:
        print(f"{MANUAL}: {error}", file=sys.stderr)
    if errors:
        return 1
    print(f"Verified {count} same-page anchor references in the maintained manual")
    return 0


if __name__ == "__main__":
    sys.exit(main())
