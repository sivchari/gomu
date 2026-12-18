#!/usr/bin/env python3
"""Prints the runs of bench.sh as a Markdown table."""
import json
import os
import re
import sys


def wall_text(sec):
    if sec < 60:
        return f"{sec:.1f}s"
    m, s = divmod(int(round(sec)), 60)
    return f"{m}m{s:02d}s"


def gomagi(d):
    path = os.path.join(d, "log.txt")
    log = open(path).read() if os.path.exists(path) else ""
    r = {}
    for key, pat in [("killed", r"Killed: (\d+)"), ("survived", r"Lived: (\d+)"),
                     ("not covered", r"Not covered: (\d+)"), ("timed out", r"Timed out: (\d+)"),
                     ("not viable", r"Not viable: (\d+)")]:
        m = re.search(pat, log)
        if m:
            r[key] = int(m.group(1))
    if r:
        r["mutants"] = sum(r.values())
    return r


def gomu(d):
    path = os.path.join(d, "report.json")
    if not os.path.exists(path):
        return {}
    s = json.load(open(path))
    st = s.get("statistics", {})
    results = s.get("results") or []
    return {"mutants": s.get("totalMutants"), "killed": st.get("killed"),
            "survived": st.get("survived"), "timed out": st.get("timedOut"),
            "not viable": st.get("notViable"), "errors": st.get("errors"),
            "cached": sum("(cached)" in (r.get("output") or "") for r in results)}


def read(d, name, default=""):
    path = os.path.join(d, name)
    return open(path).read().strip() if os.path.exists(path) else default


def main():
    runs = sys.argv[1]
    cols = ["killed", "survived", "timed out", "not covered", "not viable", "errors", "cached"]
    print("| run | wall | mutants | per mutant | " + " | ".join(cols) + " | exit |")
    print("|---|---:|---:|---:|" + "---:|" * len(cols) + "---|")
    for name in sorted(os.listdir(runs)):
        d = os.path.join(runs, name)
        r = gomagi(d) if name.endswith("-gomagi") else gomu(d)
        wall = read(d, "wall.txt")
        n = r.get("mutants")
        per = f"{float(wall) / n * 1000:.0f} ms" if wall and n else ""
        cells = [str(r[c]) if r.get(c) is not None else "-" for c in cols]
        print(f"| {name} | {wall_text(float(wall)) if wall else ''} | {n or ''} | {per} | "
              + " | ".join(cells) + f" | {read(d, 'exit.txt', 'running')} |")


main()
