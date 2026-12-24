#!/usr/bin/env python3
"""Validate pull request title format and required description sections."""

from __future__ import annotations

import os
import re
import sys

EMOJI_TITLE_RE = re.compile(
    r"^[\U0001F000-\U0001FAFF\u2300-\u23FF\u2600-\u27BF\u2B00-\u2BFF]\s+\S"
)
REQUIRED_SECTIONS = ("Summary", "Tests", "Checklist")


def strip_html_comments(text: str) -> str:
    return re.sub(r"<!--.*?-->", "", text, flags=re.DOTALL)


def section_content(body: str, heading: str) -> str | None:
    heading_re = re.compile(
        rf"^##\s+{re.escape(heading)}\s*$", re.MULTILINE | re.IGNORECASE
    )
    match = heading_re.search(body)
    if match is None:
        return None
    rest = body[match.end() :]
    next_heading = re.search(r"^##\s+", rest, re.MULTILINE)
    content = rest[: next_heading.start()] if next_heading else rest
    return content.strip()


def main() -> int:
    title = os.environ.get("PR_TITLE", "").strip()
    body = os.environ.get("PR_BODY", "")
    errors: list[str] = []

    if not title:
        errors.append("PR title is empty")
    elif not EMOJI_TITLE_RE.match(title):
        errors.append(
            "PR title must start with an emoji followed by a concise description "
            "(for example: '✨ add ...')"
        )

    cleaned_body = strip_html_comments(body)
    for heading in REQUIRED_SECTIONS:
        content = section_content(cleaned_body, heading)
        if content is None:
            errors.append(f"PR description must contain a '## {heading}' section")
        elif not content:
            errors.append(f"PR section '## {heading}' must not be empty")

    if errors:
        print("PR metadata validation failed:")
        for error in errors:
            print(f"::error::{error}")
        return 1

    print("PR metadata OK")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
