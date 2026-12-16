#!/usr/bin/env python3
"""Fail if a library module imports the root module (#359).

The libraries listed in go.work (everything except ".") are meant to be usable on
their own, so none of them may depend on the root module, directly or through
another library. Each is checked standalone (GOWORK=off) with `go list -deps -test`.

Run: python3 -I tools/check_boundaries.py   (also run by `make test`)
"""
import os
import pathlib
import re
import subprocess
import sys

ROOT = pathlib.Path(__file__).resolve().parent.parent


def modules():
    text = (ROOT / "go.work").read_text(encoding="utf-8")
    block = re.search(r"^use \((.*?)^\)", text, re.S | re.M).group(1)
    return [line.strip() for line in block.splitlines() if line.strip()]


def module_path(directory):
    text = (ROOT / directory / "go.mod").read_text(encoding="utf-8")
    return re.search(r"^module\s+(\S+)", text, re.M).group(1)


def main():
    root_path = module_path(".")
    env = dict(os.environ, GOWORK="off")
    failures = []
    for directory in modules():
        if directory == ".":
            continue
        run = subprocess.run(
            ["go", "list", "-deps", "-test", "-f", "{{with .Module}}{{.Path}}{{end}}", "./..."],
            cwd=ROOT / directory, env=env, capture_output=True, text=True, encoding="utf-8")
        if run.returncode:
            failures.append(f"{directory}: go list failed:\n{run.stderr.strip()}")
            continue
        if root_path in set(run.stdout.split()):
            failures.append(f"{directory}: depends on the root module {root_path}")
    for f in failures:
        print("boundary violation:", f, file=sys.stderr)
    if failures:
        return 1
    print("boundaries ok: no library module depends on the root module")
    return 0


if __name__ == "__main__":
    sys.exit(main())
