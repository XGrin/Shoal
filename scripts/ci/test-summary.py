#!/usr/bin/env python3
"""Summarize ``go test -json`` output: which tests failed, how often, and whether they reproduce.

Usage: test-summary.py TESTS.json [--rerun]

Without --rerun, report every failed test with its failure count over runs; for
repeated runs (-count, -cpu) that shows whether a failure is intermittent. With
--rerun, run the failed tests of each package once more and label each one
"reproduces" or "intermittent". The exit status is 1 when anything failed, so a
passing rerun never turns a red run green.

A runtime fatal error ("concurrent map read and map write", "stack overflow") or a
signal ends the test binary without a --- FAIL line, so test2json records no
result for the test that was running. Its output would otherwise never be shown.
"""
import collections
import json
import os
import subprocess
import sys

OUTPUT_LINES = 12


def parse(lines):
    """Count run, result and fail events per (package, test) and keep their output."""
    runs, fails, results = collections.Counter(), collections.Counter(), collections.Counter()
    output, package_output = collections.defaultdict(list), collections.defaultdict(list)
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            continue  # the go command's own messages are not test events
        action, test, key = event.get("Action"), event.get("Test"), (event.get("Package", ""), event.get("Test"))
        if action == "run":
            runs[key] += 1
        elif action in ("pass", "fail", "skip"):
            results[key] += 1
            if action == "fail":
                fails[key] += 1
        elif action == "output":
            (output if test else package_output)[key].append(event.get("Output", ""))
    return runs, fails, results, output, package_output


def load(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return parse(f)


def rerun_failed(package, tests):
    names = sorted({test.split("/")[0] for test in tests})
    pattern = "^(" + "|".join(names) + ")$"
    result = subprocess.run(["go", "test", "-race", "-count=1", "-json", "-run", pattern, package],
                            capture_output=True, text=True)
    return parse(result.stdout.splitlines()), result.returncode


def top(test):
    return test.split("/")[0]


def messages(lines):
    """Test output without framing lines; repeated runs print the same failure again."""
    kept = []
    for line in lines:
        line = line.rstrip()
        if line.strip() and not line.startswith("=== ") and (not kept or kept[-1] != line):
            kept.append(line)
    return kept

def report(runs, fails, results, output, package_output, rerun):
    lines = []
    for package in sorted({package for package, _ in fails}):
        failed = sorted(test for (pkg, test) in fails if pkg == package and test)
        lines.append(package)
        if (package, None) in fails:
            lines += ["    " + line for line in messages(package_output[(package, None)])[-OUTPUT_LINES:]]
        died = sorted(test for (pkg, test), n in runs.items() if pkg == package and test and results[(pkg, test)] < n)
        for test in died:
            lines.append(f"    {test}: test binary exited before a result was reported ({results[(package, test)]} of {runs[(package, test)]} runs finished)")
            lines += ["        " + line for line in messages(output[(package, test)])[:OUTPUT_LINES]]
        for test in failed:
            if test:
                lines.append(f"    {test}: failed {fails[(package, test)]} of {runs[(package, test)]} runs")
        for name in sorted({top(test) for test in failed if test}):
            transcript = [line for key, chunk in output.items() if key[0] == package and key[1] and top(key[1]) == name for line in chunk]
            lines += ["        " + line for line in messages(transcript)[-OUTPUT_LINES:]]
        if rerun:
            (again_runs, again_fails, _, _, _), status = rerun_failed(package, [test for test in failed if test])
            for name in sorted({top(test) for test in failed if test}):
                if again_fails[(package, name)]:
                    state = "reproduces"
                elif again_runs[(package, name)]:
                    state = "intermittent (passed when run again)"
                else:
                    state = f"could not be rerun (go test exit {status})"
                lines.append(f"    {name}: {state}")
    return lines


def main(argv):
    if len(argv) < 2:
        sys.exit(__doc__)
    rerun = "--rerun" in argv[2:]
    lines = report(*load(argv[1]), rerun)
    if not lines:
        print("All tests passed.")
        return 0
    text = "\n".join(lines)
    print(text)
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            summary.write("\n```\n" + text + "\n```\n\n")
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))
