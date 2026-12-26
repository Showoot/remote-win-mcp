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

# What the node itself prints. The canonical English pages have to quote these byte for byte
# instead of translating them: a reader who is told the warning says "did you mean" will grep
# the output for a sentence that never appears. The pattern heuristic in literal_patterns()
# catches the ones written as code spans; this list carries the ones embedded in prose.
RUNTIME_OUTPUT = [
    "【本机已用 --deny-tools 关闭",
    "● AI 控制中",
    "已被暂停 · 智能体已无法操作这台机器",
    "支持的动作: ",
    "制表符 (U+0009)",
    "本工具不认识",
    "计数: ",
    "初始文本",
    "UIA 写入 ✓ 中文100%",
]

# Strings that must appear verbatim in every language of the front page: a fact that
# drifted in one translation is a documentation bug, not a wording choice.
FACTS = [
    "0.1.10",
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
    """A front page may describe `docs/` in only one language: the one docs/ is written in.

    Only the text after the first `docs/` on a line counts, so "Chinese copies live under
    docs/zh-CN/" is not read as a claim that docs/ is Chinese.
    """
    wrong = LANGUAGE_WORDS["english" if actual == "chinese" else "chinese"]
    right = LANGUAGE_WORDS[actual]
    stated = False
    for n, line in enumerate(text.split("\n"), 1):
        # `docs/zh-CN/` is a path to the Chinese copy, not a claim about docs/, so a mention
        # of it never counts as the line's language statement.
        at = [m.start() for m in re.finditer(r"docs/", line) if not line[m.start() + 5:].startswith("zh-CN/")]
        if not at:
            continue
        tail = line[at[0]:]
        for word in wrong:
            if word in tail:
                problems.append("%s: line %d says docs/ is %s, but docs/ is written in %s"
                                % (rel, n, word, actual))
        if any(word in tail for word in right):
            stated = True
    if not stated:
        problems.append("%s: no line says which language docs/ is written in" % rel)


def strip_code(text):
    """Blank out fenced blocks and inline code spans, keeping the line numbering."""
    text = re.sub(r"```[^\n]*\n.*?```", lambda m: "\n" * m.group(0).count("\n"), text, flags=re.S)
    return re.sub(r"`[^`\n]*`", "", text)


def literal_patterns():
    """Patterns for what the program itself prints, taken from CJK string literals in the sources.

    A Chinese code span in a doc that matches one of these is quoting runtime output, so
    translating it would tell the reader to look for text the node never emits.
    """
    files = glob.glob(os.path.join(ROOT, "internal", "**", "*.go"), recursive=True)
    files += glob.glob(os.path.join(ROOT, "scripts", "*.py"))
    files += glob.glob(os.path.join(ROOT, "scripts", "*.ps1"))
    files += glob.glob(os.path.join(ROOT, "main.go"))
    quoted = re.compile(r"[\"`']([^\"`'\n]{2,160})[\"`']")
    out = set()
    for path in files:
        for m in quoted.finditer(read(path)):
            text = m.group(1)
            if not has_cjk(text):
                continue
            parts = re.split(r"%[a-zA-Z]|\{\w*\}|\$\w+", text)
            if sum(len(p.strip()) for p in parts) < 4:
                continue
            out.add(".*".join(re.escape(p.strip()) for p in parts))
    return out


def main():
    problems = []
    actual = docs_language(ROOT)
    literals = literal_patterns()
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

    # docs/ holds the canonical language and docs/zh-CN/ the Chinese copy; a volume missing
    # from either side, or Chinese left in canonical prose, is a half-finished port.
    en = {os.path.basename(p) for p in glob.glob(os.path.join(ROOT, "docs", "*.md"))}
    zh = {os.path.basename(p) for p in glob.glob(os.path.join(ROOT, "docs", "zh-CN", "*.md"))}
    for name in sorted(en - zh):
        problems.append("docs/zh-CN/%s: no Chinese copy of docs/%s" % (name, name))
    for name in sorted(zh - en):
        problems.append("docs/%s: no canonical English page for docs/zh-CN/%s" % (name, name))
    for name in sorted(en & zh):
        rel = "docs/" + name
        text = read(os.path.join(ROOT, *rel.split("/")))
        for n, line in enumerate(strip_code(text).split("\n"), 1):
            if has_cjk(line):
                problems.append("%s: CJK in canonical prose at line %d" % (rel, n))
        if "](zh-CN/" + name + ")" not in text:
            problems.append("%s: no link to the Chinese copy" % rel)
        # A Chinese code span that the program itself prints is data, not wording: the
        # translation has to carry it byte for byte or the reader greps for text that
        # never appears.
        ztext = read(os.path.join(ROOT, "docs", "zh-CN", name))
        for span in re.findall(r"`([^`\n]+)`", ztext):
            if has_cjk(span) and any(re.search(p, span) for p in literals) and span not in text:
                problems.append("%s: dropped the literal output %r" % (rel, span))
    canonical = "".join(read(os.path.join(ROOT, "docs", n)) for n in sorted(en))
    for lit in RUNTIME_OUTPUT:
        if lit not in canonical:
            problems.append("docs/: nothing quotes the node's own output %r" % lit)
    for name in sorted(zh):
        rel = "docs/zh-CN/" + name
        text = read(os.path.join(ROOT, "docs", "zh-CN", name))
        if "Canonical version" not in text:
            problems.append("%s: does not point at the canonical English page" % rel)
        check_tables(rel, text, problems)
        check_links(rel, text, problems)

    if problems:
        for p in problems:
            print("FAIL " + p)
        print("%d problem(s)" % len(problems))
        return 1
    print("OK: %d front pages + docs, structure and facts in step" % len(files))
    return 0


if __name__ == "__main__":
    sys.exit(main())
