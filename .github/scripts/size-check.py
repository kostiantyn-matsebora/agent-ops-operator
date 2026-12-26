#!/usr/bin/env python3
"""The manager's size check (manager-modulith design D11).

A whole-tree ceiling over the non-test, non-generated Go files of the manager:

  function-too-long   a function or closure body passes 100 lines
  file-too-long       a file passes 600 lines

The Go gate's `funlen` (60 lines, 40 statements) already judges the lines a change
ADDS, stricter, and stays. This catches what predates the gate: it measures the
tree, not the diff.

GENERATED FILES ARE EXEMPT: a `// Code generated ... DO NOT EDIT.` header before
the package clause. Test files are exempt.

HOW A FUNCTION IS MEASURED. There is no Go parser in this repository's script
suite, so the scanner blanks comments, strings, runes and raw strings, then reads
the signature after each `func` keyword and matches braces to the end of its body.
A function counts from its `func` line to its closing brace, inclusive. A closure
counts separately and is named `<enclosing>.func<N>`, N its order inside the
nearest enclosing declaration, a closure included (`Outer.func1.func1`).

THERE IS NO BASELINE and no option that accepts a known violation: a function or
file over the limit fails, wherever it is.

Usage:
    size-check.py [--root DIR] [--max-function N] [--max-file N]

Exit status: 0 clean, 1 violations.
"""

import argparse
import os
import re
import sys

ROOT = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
DEFAULT_ROOT = os.path.join(ROOT, "platform", "manager")
MAX_FUNCTION = 100
MAX_FILE = 600
GENERATED = re.compile(r"^// Code generated .* DO NOT EDIT\.$")
IDENT = re.compile(r"[A-Za-z_][A-Za-z0-9_]*")


def is_generated(text):
    for line in text.splitlines():
        s = line.strip()
        if GENERATED.match(s):
            return True
        if s and not s.startswith("//") and not s.startswith("/*") and not s.startswith("*"):
            return False
    return False


def blank(src):
    """The source with comments, strings, runes and raw strings replaced by spaces.
    Newlines survive, so an offset keeps its line number."""
    out, i, n = [], 0, len(src)

    def pad(chunk):
        return "".join(c if c == "\n" else " " for c in chunk)

    while i < n:
        c = src[i]
        two = src[i:i + 2]
        if two == "//":
            j = src.find("\n", i)
            j = n if j < 0 else j
        elif two == "/*":
            j = src.find("*/", i + 2)
            j = n if j < 0 else j + 2
        elif c == "`":
            j = src.find("`", i + 1)
            j = n if j < 0 else j + 1
        elif c in "\"'":
            j = i + 1
            while j < n and src[j] != c and src[j] != "\n":
                j += 2 if src[j] == "\\" else 1
            j = min(j + 1, n)
        else:
            out.append(c)
            i += 1
            continue
        out.append(pad(src[i:j]))
        i = j
    return "".join(out)


def match(s, i, open_c, close_c):
    """Index of the bracket closing the one at s[i]."""
    depth = 0
    for j in range(i, len(s)):
        if s[j] == open_c:
            depth += 1
        elif s[j] == close_c:
            depth -= 1
            if depth == 0:
                return j
    return -1


def skip_ws(s, i):
    while i < len(s) and s[i].isspace():
        i += 1
    return i


def body_open(s, i):
    """From the end of the parameters, the index of the `{` opening a body, or -1
    when this `func` is a type with no body."""
    n = len(s)
    while i < n:
        c = s[i]
        if c in "([":
            i = match(s, i, c, ")" if c == "(" else "]")
            if i < 0:
                return -1
        elif c == "{":
            prev = s[:i].rstrip()
            if prev.endswith("struct") or prev.endswith("interface"):
                i = match(s, i, "{", "}")
                if i < 0:
                    return -1
            else:
                return i
        elif c in "\n,);=:}":
            return -1
        i += 1
    return -1


def signature_end(s, p):
    """After `func` at p: the index of the body's `{`, the name, or (-1, None)."""
    i = skip_ws(s, p + 4)
    declaration = p == 0 or s[p - 1] == "\n"
    name = None
    if i < len(s) and s[i] == "(":
        close = match(s, i, "(", ")")
        if close < 0:
            return -1, None
        if declaration:  # a receiver: the name and the real parameters follow
            recv = s[i + 1:close]
            tokens = IDENT.findall(re.sub(r"\[[^\]]*\]", "", recv))
            recv_type = tokens[-1] if tokens else ""
            i = skip_ws(s, close + 1)
            m = IDENT.match(s, i)
            if not m:
                return -1, None
            name = f"{recv_type}.{m.group(0)}"
            i = skip_ws(s, m.end())
            if i < len(s) and s[i] == "[":
                i = skip_ws(s, match(s, i, "[", "]") + 1)
            if i >= len(s) or s[i] != "(":
                return -1, None
            close = match(s, i, "(", ")")
        i = close + 1
    else:
        m = IDENT.match(s, i)
        if not m:
            return -1, None
        name = m.group(0)
        i = skip_ws(s, m.end())
        if i < len(s) and s[i] == "[":
            i = skip_ws(s, match(s, i, "[", "]") + 1)
        if i >= len(s) or s[i] != "(":
            return -1, None
        i = match(s, i, "(", ")") + 1
    return body_open(s, i), name


class UnparsableFunction(ValueError):
    """A `func` body whose braces never balance; carries the line it opens on."""


def functions(src):
    """-> [(name, first_line, last_line)] for every function and closure."""
    s = blank(src)
    found = []  # (name, start offset, end offset)
    decls = []  # (name, start, end, closure counter)
    for m in re.finditer(r"\bfunc\b", s):
        p = m.start()
        # a `func` is a declaration only at the start of a line
        open_at, name = signature_end(s, p)
        if open_at < 0:
            continue
        end = match(s, open_at, "{", "}")
        if end < 0:  # a body that never closes is a file this check cannot read
            raise UnparsableFunction(s.count("\n", 0, p) + 1)
        top = p == 0 or s[p - 1] == "\n"
        if top and name is not None:
            decls.append([name, p, end, 0])
            found.append((name, p, end))
            continue
        owner = next((d for d in reversed(decls) if d[1] < p < d[2]), None)
        if owner is None:
            owner = ["<package>", 0, len(s), 0]
            decls.append(owner)
        owner[3] += 1
        closure = f"{owner[0]}.func{owner[3]}"
        found.append((closure, p, end))
        # a closure is itself an enclosing declaration for the closures inside it
        decls.append([closure, p, end, 0])
    line_of = lambda off: s.count("\n", 0, off) + 1  # noqa: E731
    return [(nm, line_of(a), line_of(b)) for nm, a, b in found]


def go_files(root):
    for d, dirs, names in os.walk(root):
        dirs[:] = sorted(x for x in dirs if x not in ("vendor", "testdata") and not x.startswith((".", "_")))
        for nm in sorted(names):
            if nm.endswith(".go") and not nm.endswith("_test.go"):
                yield os.path.join(d, nm)


def find(root, max_function, max_file):
    """-> [(key, path, line, rule, message)]"""
    found = []
    for path in go_files(root):
        with open(path, encoding="utf-8") as fh:
            src = fh.read()
        if is_generated(src):
            continue
        rel = os.path.relpath(path, root)
        total = len(src.splitlines())
        if total > max_file:
            found.append((f"file {rel}", path, 1, "file-too-long", f"{total} lines, limit {max_file}"))
        try:
            funcs = functions(src)
        except UnparsableFunction as err:
            found.append((f"parse {rel}", path, err.args[0], "unparsable",
                          "the function opening here has no closing brace"))
            continue
        for name, a, b in funcs:
            size = b - a + 1
            if size > max_function:
                found.append((f"function {rel} {name}", path, a, "function-too-long",
                              f"{name} is {size} lines, limit {max_function}"))
    return found


def main(argv=None):
    ap = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    ap.add_argument("--root", default=DEFAULT_ROOT)
    ap.add_argument("--max-function", type=int, default=MAX_FUNCTION)
    ap.add_argument("--max-file", type=int, default=MAX_FILE)
    a = ap.parse_args(argv)

    found = find(a.root, a.max_function, a.max_file)
    for _key, path, line, rule, msg in sorted(found, key=lambda x: (x[1], x[2])):
        print(f"{os.path.relpath(path)}:{line}: {rule}: {msg}")
    if found:
        print(f"size: {len(found)} problem(s)", file=sys.stderr)
        return 1
    print("size: clean")
    return 0


if __name__ == "__main__":
    sys.exit(main())
