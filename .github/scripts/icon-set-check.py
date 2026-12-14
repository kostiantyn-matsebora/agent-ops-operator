#!/usr/bin/env python3
"""The built-in icon set is a closed list with three checked copies.

`entity-icons` (`openspec/changes/entity-icons/specs/entity-icons/spec.md`)
names a drafted `aops:` set — thirteen kind defaults, ten existing names,
eight generic ones, a fourth group of chart-object identities (one per
chart-rendered object that would otherwise share an icon) and a fifth group
of product marks — and says every drawing surface that draws `aops:`
references carries every name in it.

Three copies exist, and nothing but this script reads all of them together:

  * `platform/console/ui/src/icons/builtin.ts`'s `BUILTIN_ICONS` — name -> SVG
    path, the SOURCE.
  * `channels/telegram/vocabulary.go`'s `builtinEmoji` — name -> emoji, a
    text surface's rendering.
  * `docs/assets/css/agentops.css`'s `.ao-icon-*` block — kind name -> CSS
    mask, the site's copy, KINDS ONLY (the thirteen kind defaults, not the
    other names in the set).

This FAILS when:

  * a name in the spec's closed list is missing from the console set or from
    Telegram's map;
  * a kind whose `.ao-icon-*` mask exists encodes a DIFFERENT path than the
    console's `BUILTIN_ICONS` entry for that same kind;
  * a markdown page under `docs/` names an `.ao-icon-<name>` kramdown
    attribute class the stylesheet does not define (design D-7's own risk:
    renaming a site class silently breaks a page still using the old name).

The name list is never hardcoded here — it is read from the spec page, which
is the authoritative copy of the list itself.

Usage:
    icon-set-check.py                read the real tree, exit 1 if anything is wrong
    icon-set-check.py --show        ... and print the literal path/mask that disagreed
    icon-set-check.py --counts      per-rule counts, nothing else
    icon-set-check.py --spec/--console/--telegram/--css <path>
                                     read the named file instead (fixtures)
    icon-set-check.py --docs <path>...
                                     read the named markdown file(s) instead (fixtures)

Exit status is 1 when anything is reported.
"""

import argparse
import glob
import re
import sys
from collections import Counter
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]

SPEC_DEFAULT = ROOT / "openspec/changes/entity-icons/specs/entity-icons/spec.md"
CONSOLE_DEFAULT = ROOT / "platform/console/ui/src/icons/builtin.ts"
TELEGRAM_DEFAULT = ROOT / "channels/telegram/vocabulary.go"
CSS_DEFAULT = ROOT / "docs/assets/css/agentops.css"
DOCS_GLOB_DEFAULT = str(ROOT / "docs" / "**" / "*.md")

NAME = r"[a-z][a-z0-9-]*"


# ---- the spec page: the authoritative name list ---------------------------

def markdown_tables(text: str) -> list[tuple[list[str], list[list[str]], int]]:
    """Every `| ... |` table in `text`, as (header cells, data rows, the
    line index right after the table's last row — so a caller needing
    what follows ONE table never has to re-scan from the top of the
    document for it)."""
    lines = text.splitlines()
    tables = []
    i = 0
    sep = re.compile(r"^\s*\|[\s:|-]+\|\s*$")
    while i < len(lines):
        if lines[i].strip().startswith("|") and i + 1 < len(lines) and sep.match(lines[i + 1]):
            header = [c.strip() for c in lines[i].strip().strip("|").split("|")]
            rows = []
            j = i + 2
            while j < len(lines) and lines[j].strip().startswith("|"):
                rows.append([c.strip() for c in lines[j].strip().strip("|").split("|")])
                j += 1
            tables.append((header, rows, j))
            i = j
        else:
            i += 1
    return tables


def backticked(cell: str) -> list[str]:
    return re.findall(r"`([^`]+)`", cell)


def load_spec(path: Path) -> tuple[set[str], dict[str, str]]:
    """(every closed-set name, {Kind: its default built-in name}) from the
    spec page's two tables — never hardcoded, this IS the authority."""
    text = path.read_text(encoding="utf-8")
    lines = text.splitlines()
    tables = markdown_tables(text)

    names: set[str] = set()
    kind_defaults: dict[str, str] = {}
    fence_from_line: int | None = None

    for header, rows, end_line in tables:
        if header == ["Group", "Names"]:
            for row in rows:
                cell_names = backticked(row[1])
                names.update(cell_names)
                if row[0] == "Chart object identities" and not cell_names:
                    fence_from_line = end_line
        elif header == ["Kind", "Default icon"]:
            for row in rows:
                kind = backticked(row[0])[0]
                ref = backticked(row[1])[0]
                default_name = ref.split(":", 1)[1] if ":" in ref else ref
                kind_defaults[kind] = default_name

    if fence_from_line is not None:
        # Scoped to AFTER this table's last row — an earlier, unrelated fence
        # anywhere above it in the document must never be the one matched.
        rest = "\n".join(lines[fence_from_line:])
        fence = re.search(r"```\n(.*?)\n```", rest, re.S)
        if fence:
            names.update(re.findall(NAME, fence.group(1)))

    return names, kind_defaults


# ---- the console: BUILTIN_ICONS, name -> SVG path --------------------------

ENTRY = re.compile(
    r"(?:'(" + NAME + r")'|(" + NAME + r"))\s*:\s*((?:'(?:[^'\\]|\\.)*'\s*\+?\s*)+),?"
)
QUOTED = re.compile(r"'((?:[^'\\]|\\.)*)'")


def load_console(path: Path) -> dict[str, str]:
    text = path.read_text(encoding="utf-8")
    m = re.search(r"BUILTIN_ICONS\s*:\s*Record<string,\s*string>\s*=\s*\{(.*?)\n\}", text, re.S)
    if not m:
        raise SystemExit(f"icon-set-check: cannot find BUILTIN_ICONS in {path} — its declaration changed shape, fix the reader, not the file")
    icons = {}
    for em in ENTRY.finditer(m.group(1)):
        name = em.group(1) or em.group(2)
        icons[name] = "".join(QUOTED.findall(em.group(3)))
    return icons


# ---- Telegram: builtinEmoji, name -> emoji ---------------------------------

def load_telegram(path: Path) -> dict[str, str]:
    text = path.read_text(encoding="utf-8")
    m = re.search(r"builtinEmoji\s*=\s*map\[string\]string\{(.*?)\n\}", text, re.S)
    if not m:
        raise SystemExit(f"icon-set-check: cannot find builtinEmoji in {path} — its declaration changed shape, fix the reader, not the file")
    return dict(re.findall(r'"(' + NAME + r')":\s*"([^"]*)"', m.group(1)))


# ---- the site: .ao-icon-<name>, kind name -> CSS mask path ----------------

# A rule's full selector list, comma-separated — `.ao-icon-a, .ao-icon-b {
# ... }` names TWO classes with one body, and a regex anchored on one
# selector immediately before `{` would silently see only the first.
CSS_RULE = re.compile(r"([^{}]+)\{([^}]*)\}", re.S)
# Matches the TRAILING `.ao-icon-<name>` token, not the whole selector — a
# theme-qualified rule (`html.dark .ao-icon-foo { ... }`) still names foo.
SELECTOR = re.compile(r"\.ao-icon-(" + NAME + r")$")
# `url(...)` may be double-quoted, single-quoted, or bare — only the first
# form used to match, so a single-quoted or unquoted glyph read as absent.
GLYPH_URL = re.compile(
    r"--ao-glyph:\s*url\(\s*(?:\"([^\"]*)\"|'([^']*)'|([^)\s][^)]*))\s*\)"
)
PATH_D = re.compile(r"d=['\"]([^'\"]*)['\"]")


def load_site_masks(path: Path) -> tuple[dict[str, str], set[str], set[str]]:
    """({name -> CSS mask path}, {every `.ao-icon-<name>` class the
    stylesheet defines}, {a defined class whose `--ao-glyph` value GLYPH_URL
    could not parse}). The second is wider than the first's keys: a class
    with no `--ao-glyph` body at all still counts as DEFINED, for the
    orphan-class check below — only a mask COMPARISON needs the path itself.
    The third exists so a glyph this script merely failed to PARSE is never
    reported the same way as a class that was never defined at all."""
    text = path.read_text(encoding="utf-8")
    masks: dict[str, str] = {}
    classes: set[str] = set()
    unparsed: set[str] = set()
    for rule in CSS_RULE.finditer(text):
        selectors, body = rule.group(1), rule.group(2)
        names = [
            m.group(1)
            for sel in selectors.split(",")
            if (m := SELECTOR.match(sel.strip()))
        ]
        if not names:
            continue
        classes.update(names)
        if "--ao-glyph" not in body:
            continue
        url = GLYPH_URL.search(body)
        if not url:
            unparsed.update(names)
            continue
        raw = next(g for g in url.groups() if g is not None)
        mask = "".join(PATH_D.findall(raw))
        for name in names:
            masks[name] = mask
    return masks, classes, unparsed


# ---- docs pages: every `{: .ao-icon-<name>}` kramdown attribute used -------

DOC_CLASS = re.compile(r"\{:[^}]*\.ao-icon-(" + NAME + r")[^}]*\}")


def load_doc_usages(paths: list[Path]) -> list[tuple[str, int, str]]:
    """(relative path, line number, name) for every `.ao-icon-<name>` a page
    names, wherever a kramdown attribute list sits in it."""
    usages = []
    for path in paths:
        try:
            text = path.read_text(encoding="utf-8")
        except (OSError, UnicodeDecodeError):
            continue
        rel = str(path.relative_to(ROOT)) if path.is_relative_to(ROOT) else str(path)
        for lineno, line in enumerate(text.splitlines(), 1):
            for name in DOC_CLASS.findall(line):
                usages.append((rel, lineno, name))
    return usages


# ---- the check --------------------------------------------------------------

def check(spec: Path, console: Path, telegram: Path, css: Path, docs: list[Path]):
    """Yield (rule, message, detail) for everything wrong. `detail` is the
    literal diverging text, or None where there is nothing more to show."""
    names, kind_defaults = load_spec(spec)
    console_icons = load_console(console)
    telegram_emoji = load_telegram(telegram)
    site_masks, site_classes, site_unparsed = load_site_masks(css)

    for name in sorted(names):
        if name not in console_icons:
            yield "console-missing", (
                f"{console.name}: built-in name `{name}` is missing from BUILTIN_ICONS"
            ), None
        if name not in telegram_emoji:
            yield "telegram-missing", (
                f"{telegram.name}: built-in name `{name}` is missing from builtinEmoji"
            ), None

    kind_names = set(kind_defaults.values())
    for name in sorted(kind_names):
        if name in site_unparsed:
            # The rule exists and declares a glyph, but this script's own
            # GLYPH_URL regex could not read its url(...) form — never
            # reported the same way as a kind the stylesheet never defines
            # at all, which would send a maintainer looking for a rule that
            # is actually already there.
            yield "css-unparsed-glyph", (
                f"{css.name}: .ao-icon-{name}'s --ao-glyph value could not be parsed"
            ), None
        elif name not in site_masks:
            # Absent entirely, not just differing — a kind the stylesheet
            # never defines at all used to pass this check silently.
            yield "css-missing", (
                f"{css.name}: no .ao-icon-{name} rule defines a kind default icon"
            ), None
        elif name in console_icons and site_masks[name] != console_icons[name]:
            yield "mask-mismatch", (
                f"{css.name}: .ao-icon-{name}'s mask differs from the console's "
                f"path for the same kind ({console.name})"
            ), f"console: {console_icons[name]!r}\n          site:    {site_masks[name]!r}"

    for name in sorted(site_classes - kind_names):
        # The reverse direction: a typo'd or orphaned CSS class that names no
        # real kind default went unnoticed before this loop existed.
        yield "css-orphan-class", (
            f"{css.name}: .ao-icon-{name} does not name a known kind default"
        ), None

    for rel, lineno, name in load_doc_usages(docs):
        if name not in site_classes:
            yield "docs-unknown-class", (
                f"{rel}:{lineno}: uses .ao-icon-{name}, which {css.name} does not define"
            ), None


def main() -> int:
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--spec", type=Path, default=SPEC_DEFAULT, help="entity-icons spec.md")
    ap.add_argument("--console", type=Path, default=CONSOLE_DEFAULT, help="console builtin.ts")
    ap.add_argument("--telegram", type=Path, default=TELEGRAM_DEFAULT, help="telegram vocabulary.go")
    ap.add_argument("--css", type=Path, default=CSS_DEFAULT, help="site agentops.css")
    ap.add_argument("--docs", nargs="+", default=None,
                     help="markdown page(s) to scan for .ao-icon-* usage (default: every docs/**/*.md)")
    ap.add_argument("--show", action="store_true", help="print the diverging path/mask text")
    ap.add_argument("--counts", action="store_true", help="per-rule counts, nothing else")
    args = ap.parse_args()

    if args.docs is None:
        docs = [Path(p) for p in sorted(glob.glob(DOCS_GLOB_DEFAULT, recursive=True))]
    else:
        docs = [Path(p) for p in args.docs]

    findings = list(check(args.spec, args.console, args.telegram, args.css, docs))
    counts = Counter(rule for rule, _, _ in findings)

    if args.counts:
        for rule in sorted(counts):
            print(f"{rule}: {counts[rule]}")
        print(f"total: {len(findings)}")
        return 1 if findings else 0

    for rule, message, detail in findings:
        print(f"[{rule}] {message}")
        if args.show and detail:
            print(f"      > {detail}")

    if findings:
        print(f"\n{len(findings)} problem(s) in the built-in icon set's three checked copies.",
              file=sys.stderr)
        for rule in sorted(counts):
            print(f"icon-set-check: {rule}: {counts[rule]}", file=sys.stderr)
        return 1

    names, _ = load_spec(args.spec)
    print(f"icon-set-check: clean ({len(names)} names, every copy agrees)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
