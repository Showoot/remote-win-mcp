#!/usr/bin/env python3
"""Check that README.md and its translations stay structurally sound and factually in step.

Usage: python scripts/check_docs.py
Reports every problem, then exits non-zero if there was any.
"""
import glob
import os
import re
import sys
import unicodedata

ROOT = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))

LANGS = ["zh-CN", "ja-JP", "ko-KR", "ru-RU", "es-ES", "pt-BR", "de-DE", "fr-FR"]
LATIN_OR_CYRILLIC = ["ru-RU", "es-ES", "pt-BR", "de-DE", "fr-FR"]

# Strings that must appear verbatim in every language of the front page: a fact that
# drifted in one translation is a documentation bug, not a wording choice.
FACTS = [
    "0.1.9",
    "192.0.2.11",
    "192.0.2.22",
    "8765",
    "ctrl+alt+f9",
    "v1.7.0",
    "1.27",
    "screen,input,window,power,uia",
    "close_window,run_command,delete_file",
    "REMOTE_WIN_MCP_TOKEN",
    "token-file",
    "version --json",
    "confirm=true",
    "build.ps1",
    "docs/deploy.md",
    "docs/limits.md",
]

BAR = ("[English](README.md) · [简体中文](README.zh-CN.md) · [日本語](README.ja-JP.md)"
       " · [한국어](README.ko-KR.md) · [Русский](README.ru-RU.md) · [Español](README.es-ES.md)"
       " · [Português](README.pt-BR.md) · [Deutsch](README.de-DE.md) · [Français](README.fr-FR.md)")


def width(s):
    return sum(2 if unicodedata.east_asian_width(c) in ("W", "F") else 1 for c in s)


def has_cjk(s):
    return re.search(r"[぀-ヿ㐀-䶿一-鿿가-힯]", s) is not None


def read(path):
    with open(path, encoding="utf-8") as fh:
        return fh.read()


def check_tables(rel, text, problems):
    lines = text.split("\n")
    i = 0
    while i < len(lines):
        if not lines[i].startswith("|"):
            i += 1
            continue
        cols, j = set(), i
        while j < len(lines) and lines[j].startswith("|"):
            cols.add(lines[j].count("|") - lines[j].count(r"\|"))
            j += 1
        if len(cols) > 1:
            problems.append("%s: table at line %d has %d different column counts %s"
                            % (rel, i + 1, len(cols), sorted(cols)))
        i = j


def check_diagrams(rel, text, problems):
    for block in re.findall(r"```[a-z]*\n(.*?)```", text, re.S):
        if "┌" not in block:
            continue
        edges = set()
        for line in block.split("\n"):
            cols = tuple(width(line[:k]) for k, ch in enumerate(line) if ch in "┌┐│└┘")
            if len(cols) >= 2:
                edges.add(cols)
        if len(edges) > 1:
            problems.append("%s: diagram box borders not on one column: %s"
                            % (rel, sorted(edges)))


def check_links(rel, text, problems):
    here = os.path.dirname(os.path.join(ROOT, rel))
    for m in re.finditer(r"\]\(([^)\s]+)\)", text):
        target = m.group(1)
        if target.startswith(("http://", "https://", "mailto:", "#")):
            continue
        if not os.path.exists(os.path.normpath(os.path.join(here, target))):
            problems.append("%s: broken link %s" % (rel, target))


def docs_language(root):
    """Decide what language docs/ is actually written in, so the front pages can be checked against it."""
    cjk = latin = 0
    for rel in glob.glob(os.path.join(root, "docs", "*.md")):
        text = read(rel)
        cjk += len(re.findall(r"[㐀-䶿一-鿿가-힯]", text))
        latin += len(re.findall(r"[A-Za-z]", text))
    return "chinese" if cjk > latin // 4 else "english"


# Words for "Chinese" and "English" in each front-page language. A line that talks about
# the language of `docs/` must name the language docs/ is really written in.
LANGUAGE_WORDS = {
    "chinese": ["Chinese", "中文", "中国語", "중국어", "китайск", "chino", "chinês", "Chinesisch", "chinois"],
    "english": ["English", "英文", "英語", "영어", "английск", "inglés", "inglês", "Englisch", "anglais"],
}


def check_docs_language_claim(rel, text, actual, problems):
    wrong = LANGUAGE_WORDS["english" if actual == "chinese" else "chinese"]
    for n, line in enumerate(text.split("\n"), 1):
        tail = line[line.rfind("docs/"):] if "docs/" in line else ""
        for word in wrong:
            if word in tail:
                problems.append("%s: line %d says docs/ is %s, but docs/ is written in %s"
                                % (rel, n, word, actual))


def main():
    problems = []
    actual = docs_language(ROOT)
    files = ["README.md"] + ["README.%s.md" % code for code in LANGS]
    for rel in files:
        path = os.path.join(ROOT, rel)
        if not os.path.exists(path):
            problems.append("%s: missing" % rel)
            continue
        text = read(path)
        if text.count("```") % 2:
            problems.append("%s: unbalanced code fence" % rel)
        check_tables(rel, text, problems)
        check_diagrams(rel, text, problems)
        check_links(rel, text, problems)
        if BAR not in text:
            problems.append("%s: language bar missing or differs from the other files" % rel)
        if rel != "README.md" and "](README.md)" not in text:
            problems.append("%s: no link back to the canonical README.md" % rel)
        check_docs_language_claim(rel, text, actual, problems)
        code = rel[len("README."):-len(".md")] if rel != "README.md" else "en"
        if code in LATIN_OR_CYRILLIC:
            for n, line in enumerate(text.split("\n"), 1):
                if BAR in line or "remote-win-node" in line:
                    continue
                if has_cjk(line):
                    problems.append("%s: CJK characters outside the language bar at line %d" % (rel, n))
        for fact in FACTS:
            if fact not in text:
                problems.append("%s: missing fact %r" % (rel, fact))

    for rel in sorted(glob.glob(os.path.join(ROOT, "docs", "*.md"))):
        check_tables(os.path.relpath(rel, ROOT).replace("\\", "/"), read(rel), problems)
        check_links(os.path.relpath(rel, ROOT).replace("\\", "/"), read(rel), problems)

    if problems:
        for p in problems:
            print("FAIL " + p)
        print("%d problem(s)" % len(problems))
        return 1
    print("OK: %d front pages + docs, structure and facts in step" % len(files))
    return 0


if __name__ == "__main__":
    sys.exit(main())
