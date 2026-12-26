#!/usr/bin/env python3
"""Convert `go test -json` output to JUnit XML. Stdlib only.

usage: go-json-to-junit.py [input-file] --out junit.xml   (reads stdin if no input file)
"""
import argparse, json, sys
from collections import OrderedDict
from xml.sax.saxutils import escape, quoteattr


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("input", nargs="?", default="-")
    ap.add_argument("--out", required=True)
    a = ap.parse_args()
    src = sys.stdin if a.input == "-" else open(a.input, encoding="utf-8", errors="replace")

    tests = OrderedDict()  # (pkg, test) -> {"out": [], "res": None, "t": 0.0}
    pkgs = OrderedDict()   # pkg -> {"out": [], "res": None, "t": 0.0}
    for line in src:
        line = line.strip()
        if not line.startswith("{"):
            continue
        try:
            e = json.loads(line)
        except ValueError:
            continue
        pkg, name, act = e.get("Package", ""), e.get("Test"), e.get("Action")
        p = pkgs.setdefault(pkg, {"out": [], "res": None, "t": 0.0})
        t = tests.setdefault((pkg, name), {"out": [], "res": None, "t": 0.0}) if name else None
        tgt = t if t is not None else p
        if act == "output":
            tgt["out"].append(e.get("Output", ""))
        elif act in ("pass", "fail", "skip"):
            tgt["res"] = act
            tgt["t"] = e.get("Elapsed", 0.0) or 0.0

    cases = []
    for (pkg, name), t in tests.items():
        cases.append((pkg, name, t))
    # Package-level failures with no failing test (build errors, panics, timeouts).
    failed_pkgs = {pk for (pk, _), t in tests.items() if t["res"] == "fail"}
    for pkg, p in pkgs.items():
        if p["res"] == "fail" and pkg not in failed_pkgs:
            cases.append((pkg, "[package]", p))

    n = len(cases)
    nf = sum(1 for _, _, t in cases if t["res"] == "fail")
    ns = sum(1 for _, _, t in cases if t["res"] == "skip")
    total = sum(p["t"] for p in pkgs.values())
    with open(a.out, "w", encoding="utf-8") as f:
        f.write('<?xml version="1.0" encoding="UTF-8"?>\n')
        f.write('<testsuites tests="%d" failures="%d" skipped="%d" time="%.3f">\n' % (n, nf, ns, total))
        by_pkg = OrderedDict()
        for c in cases:
            by_pkg.setdefault(c[0], []).append(c)
        for pkg, cs in by_pkg.items():
            f.write('  <testsuite name=%s tests="%d" failures="%d" skipped="%d">\n' % (
                quoteattr(pkg), len(cs),
                sum(1 for c in cs if c[2]["res"] == "fail"),
                sum(1 for c in cs if c[2]["res"] == "skip")))
            for _, name, t in cs:
                f.write('    <testcase classname=%s name=%s time="%.3f"' % (quoteattr(pkg), quoteattr(name), t["t"]))
                body = escape("".join(t["out"]), {"\x00": ""})
                body = "".join(ch for ch in body if ch in "\t\n\r" or ord(ch) >= 32)
                if t["res"] == "fail":
                    f.write('>\n      <failure message="failed">%s</failure>\n    </testcase>\n' % body)
                elif t["res"] == "skip":
                    f.write('>\n      <skipped/>\n    </testcase>\n')
                else:
                    f.write('/>\n')
            f.write('  </testsuite>\n')
        f.write('</testsuites>\n')


if __name__ == "__main__":
    main()
