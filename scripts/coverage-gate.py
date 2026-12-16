#!/usr/bin/env python3
"""Coverage gate for Orion: minimum 80% per Go package/module and Rust workspace."""

from __future__ import annotations

import argparse
import os
import re
import subprocess
import sys
import tempfile
from collections import defaultdict
from pathlib import Path

THRESHOLD = 80.0
ROOT = Path(__file__).resolve().parent.parent


def is_generated(path: str) -> bool:
    name = os.path.basename(path)
    return (
        "/gen/" in path
        or "/generated/" in path
        or name.endswith(".pb.go")
        or name.endswith("_grpc.pb.go")
        or name.endswith("generated.rs")
    )


def run_go_module(module: Path) -> list[str]:
    failures: list[str] = []
    with tempfile.TemporaryDirectory(prefix="orion-cov-") as tmp:
        profile = Path(tmp) / "cover.out"
        proc = subprocess.run(
            ["go", "test", "./...", "-coverprofile", str(profile)],
            cwd=module,
            text=True,
            capture_output=True,
        )
        if proc.returncode != 0:
            failures.append(f"GO TEST FAILED {module}: {proc.stderr.strip() or proc.stdout.strip()}")
            return failures
        if not profile.exists():
            failures.append(f"NO PROFILE {module}")
            return failures

        pkg_total: dict[str, int] = defaultdict(int)
        pkg_covered: dict[str, int] = defaultdict(int)
        for line in profile.read_text().splitlines():
            if not line or line.startswith("mode:"):
                continue
            # <file>:<start>,<end> <num statements> <count>
            parts = line.rsplit(" ", 2)
            if len(parts) != 3:
                continue
            location, stmts_raw, count_raw = parts
            file_path = location.rsplit(":", 1)[0]
            if is_generated(file_path):
                continue
            try:
                stmts = int(stmts_raw)
                count = int(count_raw)
            except ValueError:
                continue
            pkg = file_path.rsplit("/", 1)[0]
            pkg_total[pkg] += stmts
            if count > 0:
                pkg_covered[pkg] += stmts

        total = sum(pkg_total.values())
        covered = sum(pkg_covered.values())
        module_pct = (100.0 * covered / total) if total else 100.0
        rel = module.relative_to(ROOT)
        print(f"GO {rel}: {module_pct:.1f}% ({covered}/{total} statements)")
        if total and module_pct < THRESHOLD:
            failures.append(f"GO MODULE {rel}: {module_pct:.1f}% < {THRESHOLD:.1f}%")
        for pkg in sorted(pkg_total):
            pct = 100.0 * pkg_covered[pkg] / pkg_total[pkg]
            if pkg_total[pkg] and pct < THRESHOLD:
                failures.append(f"GO PACKAGE {pkg}: {pct:.1f}% < {THRESHOLD:.1f}%")
    return failures


def run_rust() -> list[str]:
    proc = subprocess.run(
        [
            "cargo",
            "llvm-cov",
            "--workspace",
            "--summary-only",
            "--ignore-filename-regex",
            r"(^|/)(generated|gen)(/|\.rs$)|\.pb\.go$|_grpc\.pb\.go$",
            "--fail-under-lines",
            str(THRESHOLD),
        ],
        cwd=ROOT,
        text=True,
        capture_output=True,
    )
    output = (proc.stdout + proc.stderr).strip()
    if output:
        print("\n".join(output.splitlines()[-20:]))
    if proc.returncode != 0:
        return [f"RUST WORKSPACE: coverage < {THRESHOLD:.1f}% or cargo llvm-cov failed"]
    return []


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go-only", action="store_true", help="skip Rust coverage")
    parser.add_argument("--rust-only", action="store_true", help="skip Go coverage")
    parser.add_argument("modules", nargs="*", help="limit Go check to these module paths")
    args = parser.parse_args()

    failures: list[str] = []
    if not args.rust_only:
        if args.modules:
            modules = [ROOT / m for m in args.modules]
        else:
            modules = sorted(
                p.parent for p in ROOT.rglob("go.mod")
                if not any(part in p.parts for part in (".git", "node_modules", "target", "docs-site"))
            )
        for module in modules:
            failures.extend(run_go_module(module.resolve()))

    if not args.go_only:
        failures.extend(run_rust())

    if failures:
        print(f"\nCOVERAGE GATE FAILED ({len(failures)} violation(s), minimum {THRESHOLD:.1f}%)", file=sys.stderr)
        for item in failures[:200]:
            print(f"  - {item}", file=sys.stderr)
        if len(failures) > 200:
            print(f"  ... {len(failures) - 200} more", file=sys.stderr)
        return 1

    print(f"\nCOVERAGE GATE PASSED (minimum {THRESHOLD:.1f}%)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
