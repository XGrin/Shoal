#!/usr/bin/env python3
"""Summarize ``go test -json`` output: which tests failed, how often, and whether they reproduce.

Usage: test-summary.py TESTS.json [--rerun] [--exit-code CODE]

Without --rerun, report every failed test with its failure count over runs; for
repeated runs (-count, -cpu) that shows whether a failure is intermittent. With
--rerun, run the failed tests of each package once more and label each one
"reproduces" or "intermittent". The exit status is 1 when anything failed, so a
passing rerun never turns a red run green.

When failures occur, emit structured GitHub Actions ``::error::`` workflow
command annotations to stdout (capped at 10 per step) so check run annotations
surface the root cause directly without downloading raw logs.

A runtime fatal error ("concurrent map read and map write", "stack overflow") or a
signal ends the test binary without a --- FAIL line, so test2json records no
result for the test that was running. Its output would otherwise never be shown.
"""
import collections
import dataclasses
import json
import os
import re
import subprocess
import sys

OUTPUT_LINES = 12
ANNOTATION_OUTPUT_LINES = 6
MAX_ANNOTATIONS = 10
MAX_ANNOTATION_TITLE_LEN = 120
MAX_ANNOTATION_MESSAGE_LEN = 1200

_FILE_LINE_RE = re.compile(r"^\s*([A-Za-z0-9_.\-/\\]+\.go):(\d+)(?::\d+)?:")
_STACK_FILE_LINE_RE = re.compile(r"^\s*((?:[A-Za-z]:)?[A-Za-z0-9_.\-/\\]+\.go):(\d+)\s+\+0x[0-9a-fA-F]+")


@dataclasses.dataclass
class ParsedEvents:
    runs: collections.Counter
    fails: collections.Counter
    results: collections.Counter
    output: dict
    package_output: dict
    build_output: dict = dataclasses.field(default_factory=lambda: collections.defaultdict(list))
    build_fails: set = dataclasses.field(default_factory=set)
    failed_builds: dict = dataclasses.field(default_factory=dict)
    non_json_lines: list = dataclasses.field(default_factory=list)


@dataclasses.dataclass
class FailureAnnotation:
    title: str
    message: str
    file: str = ""
    line: int = 0


def parse_events(lines):
    """Parse ``go test -json`` lines into structured counts, outputs, and build failures."""
    runs, fails, results = collections.Counter(), collections.Counter(), collections.Counter()
    output, package_output = collections.defaultdict(list), collections.defaultdict(list)
    build_output = collections.defaultdict(list)
    build_fails = set()
    failed_builds = {}
    non_json_lines = []
    for line in lines:
        try:
            event = json.loads(line)
        except ValueError:
            stripped = line.strip()
            if stripped:
                non_json_lines.append(stripped)
            continue  # the go command's own messages are not test events
        if not isinstance(event, dict):
            continue
        action = event.get("Action")
        if action == "build-output":
            import_path = event.get("ImportPath", "")
            build_output[import_path].append(event.get("Output", ""))
            continue
        if action == "build-fail":
            import_path = event.get("ImportPath", "")
            if import_path:
                build_fails.add(import_path)
            continue
        package = event.get("Package", "")
        test = event.get("Test")
        key = (package, test)
        if action == "run":
            runs[key] += 1
        elif action in ("pass", "fail", "skip"):
            results[key] += 1
            if action == "fail":
                fails[key] += 1
                failed_build = event.get("FailedBuild")
                if failed_build and package and not test:
                    failed_builds[package] = failed_build
        elif action == "output":
            (output if test else package_output)[key].append(event.get("Output", ""))
    return ParsedEvents(
        runs=runs,
        fails=fails,
        results=results,
        output=output,
        package_output=package_output,
        build_output=build_output,
        build_fails=build_fails,
        failed_builds=failed_builds,
        non_json_lines=non_json_lines,
    )


def parse(lines):
    """Count run, result and fail events per (package, test) and keep their output."""
    parsed = parse_events(lines)
    return parsed.runs, parsed.fails, parsed.results, parsed.output, parsed.package_output


def load_events(path):
    with open(path, encoding="utf-8", errors="replace") as f:
        return parse_events(f)


def load(path):
    parsed = load_events(path)
    return parsed.runs, parsed.fails, parsed.results, parsed.output, parsed.package_output


def rerun_failed(package, tests):
    names = sorted({top(test) for test in tests if test})
    if not names:
        return parse([]), 0
    pattern = "^(" + "|".join(re.escape(name) for name in names) + ")$"
    result = subprocess.run(
        ["go", "test", "-race", "-count=1", "-json", "-run", pattern, package],
        capture_output=True,
        text=True,
    )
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


def read_module_path(cwd=None):
    """Read the Go module path from go.mod in cwd, if available."""
    base = cwd or os.getcwd()
    go_mod = os.path.join(base, "go.mod")
    try:
        with open(go_mod, encoding="utf-8", errors="replace") as f:
            for line in f:
                stripped = line.strip()
                if stripped.startswith("module "):
                    return stripped.split()[1].strip('"')
    except OSError:
        return ""
    return ""


def short_package(package, module_path=""):
    """Shorten a Go import path relative to module_path when possible."""
    if not package:
        return "(unknown package)"
    if module_path:
        if package == module_path:
            return "."
        prefix = module_path + "/"
        if package.startswith(prefix):
            return package[len(prefix):]
    return package


def extract_location(lines, package="", module_path="", cwd=None):
    """Extract a repo-relative (file, line) pair from Go test or compiler output."""
    base = (cwd or os.getcwd()).replace("\\", "/").rstrip("/")
    pkg_rel = ""
    if package:
        if module_path and package == module_path:
            pkg_rel = ""
        elif module_path and package.startswith(module_path + "/"):
            pkg_rel = package[len(module_path) + 1:]
        elif package.startswith("./"):
            pkg_rel = package[2:]

    for regex in (_FILE_LINE_RE, _STACK_FILE_LINE_RE):
        for raw in lines:
            match = regex.search(raw)
            if not match:
                continue
            raw_file, raw_line = match.group(1), match.group(2)
            try:
                line_no = int(raw_line)
            except ValueError:
                continue
            if line_no <= 0:
                continue
            norm = raw_file.replace("\\", "/")
            if norm.startswith("./"):
                norm = norm[2:]
            is_abs = norm.startswith("/") or (len(norm) >= 2 and norm[1] == ":")
            if is_abs:
                if base and norm.lower().startswith((base + "/").lower()):
                    rel = norm[len(base) + 1:]
                    if rel and not rel.startswith(".."):
                        return rel, line_no
                continue
            if "/" in norm:
                if not norm.startswith(".."):
                    return norm, line_no
                continue
            if pkg_rel:
                return f"{pkg_rel}/{norm}", line_no
            if module_path and package == module_path:
                return norm, line_no
    return "", 0


def truncate(text, limit):
    if len(text) <= limit:
        return text
    if limit <= 3:
        return text[:limit]
    return text[: limit - 3].rstrip() + "..."


def escape_data(value):
    """Escape a GitHub Actions workflow command message."""
    return (
        value.replace("%", "%25")
        .replace("\r", "%0D")
        .replace("\n", "%0A")
    )


def escape_property(value):
    """Escape a GitHub Actions workflow command property value."""
    return (
        escape_data(value)
        .replace(":", "%3A")
        .replace(",", "%2C")
    )


def format_error_annotation(annotation):
    """Format a FailureAnnotation as a GitHub Actions ``::error::`` command."""
    props = []
    if annotation.file:
        props.append(f"file={escape_property(annotation.file)}")
        if annotation.line > 0:
            props.append(f"line={annotation.line}")
    title = truncate(annotation.title, MAX_ANNOTATION_TITLE_LEN)
    props.append(f"title={escape_property(title)}")
    message = truncate(annotation.message, MAX_ANNOTATION_MESSAGE_LEN)
    return f"::error {','.join(props)}::{escape_data(message)}"


def cap_annotations(annotations, max_count=MAX_ANNOTATIONS):
    """Enforce GitHub Actions' per-step error annotation cap with a summary tail."""
    if len(annotations) <= max_count:
        return list(annotations)
    kept = list(annotations[: max_count - 1])
    omitted = annotations[max_count - 1 :]
    omitted_titles = "; ".join(a.title for a in omitted)
    summary = FailureAnnotation(
        title=f"And {len(omitted)} more Go test failure(s)",
        message=(
            f"Showing first {len(kept)} of {len(annotations)} failures "
            f"(GitHub Actions limits error annotations to {max_count} per step). "
            f"Omitted: {omitted_titles}. See step summary or job log for full output."
        ),
    )
    kept.append(summary)
    return kept


def _annotation_snippet(lines):
    cleaned = [line for line in messages(lines) if not line.startswith("--- FAIL:")]
    if not cleaned:
        cleaned = messages(lines)
    return cleaned[-ANNOTATION_OUTPUT_LINES:]


def analyze(parsed, rerun=False, exit_code=0, module_path=None, cwd=None):
    """Build human-readable summary lines and structured GitHub Actions error annotations."""
    if module_path is None:
        module_path = read_module_path(cwd)

    runs = parsed.runs
    fails = parsed.fails
    results = parsed.results
    output = parsed.output
    package_output = parsed.package_output
    build_output = parsed.build_output
    build_fails = parsed.build_fails
    failed_builds = parsed.failed_builds

    lines = []
    annotations = []
    reported_build_paths = set()

    failed_packages = sorted({package for package, _ in fails})
    for package in failed_packages:
        short_pkg = short_package(package, module_path)
        failed = sorted(test for (pkg, test) in fails if pkg == package and test)
        died = sorted(
            test
            for (pkg, test), n in runs.items()
            if pkg == package and test and results[(pkg, test)] < n
        )

        lines.append(package)
        pkg_msg_lines = messages(package_output[(package, None)])

        failed_build = failed_builds.get(package)
        if failed_build:
            reported_build_paths.add(failed_build)
            build_lines = messages(build_output.get(failed_build, []))
            detail_lines = build_lines if build_lines else pkg_msg_lines
            lines += ["    " + line for line in detail_lines[-OUTPUT_LINES:]]
            file_path, line_no = extract_location(detail_lines, package, module_path, cwd)
            msg_parts = [f"Package: {package}", f"Failure: build failed ({failed_build})"]
            snippet = _annotation_snippet(detail_lines)
            if snippet:
                msg_parts.extend(snippet)
            annotations.append(
                FailureAnnotation(
                    title=f"Go build failed: {short_pkg}",
                    message="\n".join(msg_parts),
                    file=file_path,
                    line=line_no,
                )
            )
            continue

        if (package, None) in fails:
            lines += ["    " + line for line in pkg_msg_lines[-OUTPUT_LINES:]]

        for test in died:
            finished = results[(package, test)]
            total = runs[(package, test)]
            status_line = (
                f"test binary exited before a result was reported "
                f"({finished} of {total} runs finished)"
            )
            lines.append(f"    {test}: {status_line}")
            test_msgs = messages(output[(package, test)])
            lines += ["        " + line for line in test_msgs[:OUTPUT_LINES]]

            combined = list(test_msgs)
            for pline in pkg_msg_lines:
                if pline not in combined:
                    combined.append(pline)
            file_path, line_no = extract_location(combined, package, module_path, cwd)
            msg_parts = [
                f"Package: {package}",
                f"Test: {test}",
                f"Status: {status_line}",
            ]
            snippet = _annotation_snippet(combined)
            if snippet:
                msg_parts.extend(snippet)
            annotations.append(
                FailureAnnotation(
                    title=f"Go test crashed: {short_pkg} {test}",
                    message="\n".join(msg_parts),
                    file=file_path,
                    line=line_no,
                )
            )

        for test in failed:
            lines.append(f"    {test}: failed {fails[(package, test)]} of {runs[(package, test)]} runs")

        top_names = sorted({top(test) for test in failed})
        transcripts = {}
        for name in top_names:
            transcript = [
                line
                for key, chunk in output.items()
                if key[0] == package and key[1] and top(key[1]) == name
                for line in chunk
            ]
            transcripts[name] = transcript
            lines += ["        " + line for line in messages(transcript)[-OUTPUT_LINES:]]

        rerun_states = {}
        if rerun and failed:
            (again_runs, again_fails, _, _, _), status = rerun_failed(package, failed)
            for name in top_names:
                if again_fails[(package, name)]:
                    state = "reproduces"
                elif again_runs[(package, name)]:
                    state = "intermittent (passed when run again)"
                else:
                    state = f"could not be rerun (go test exit {status})"
                rerun_states[name] = state
                lines.append(f"    {name}: {state}")

        for name in top_names:
            subtests = [t for t in failed if t != name and top(t) == name]
            if (package, name) in fails:
                run_summary = f"failed {fails[(package, name)]} of {runs[(package, name)]} runs"
            else:
                run_summary = f"{len(subtests)} subtest(s) failed"
            test_desc = f"{name} ({run_summary})"
            if subtests:
                sub_parts = [
                    f"{sub[len(name) + 1:]} ({fails[(package, sub)]}/{runs[(package, sub)]})"
                    for sub in subtests[:4]
                ]
                if len(subtests) > 4:
                    sub_parts.append(f"+{len(subtests) - 4} more")
                test_desc += f"; subtests: {', '.join(sub_parts)}"

            title_suffix = ""
            rerun_state = rerun_states.get(name)
            if rerun_state == "reproduces":
                title_suffix = " [reproduces]"
            elif rerun_state and rerun_state.startswith("intermittent"):
                title_suffix = " [intermittent]"

            transcript = transcripts.get(name, [])
            file_path, line_no = extract_location(messages(transcript), package, module_path, cwd)
            msg_parts = [f"Package: {package}", f"Test: {test_desc}"]
            if rerun_state:
                msg_parts.append(f"Rerun: {rerun_state}")
            snippet = _annotation_snippet(transcript)
            if snippet:
                msg_parts.extend(snippet)
            annotations.append(
                FailureAnnotation(
                    title=f"Go test failed{title_suffix}: {short_pkg} {name}",
                    message="\n".join(msg_parts),
                    file=file_path,
                    line=line_no,
                )
            )

        if (package, None) in fails and not failed and not died:
            file_path, line_no = extract_location(pkg_msg_lines, package, module_path, cwd)
            msg_parts = [f"Package: {package}", "Failure: package-level failure"]
            snippet = _annotation_snippet(pkg_msg_lines)
            if snippet:
                msg_parts.extend(snippet)
            annotations.append(
                FailureAnnotation(
                    title=f"Go package failed: {short_pkg}",
                    message="\n".join(msg_parts),
                    file=file_path,
                    line=line_no,
                )
            )

    for import_path in sorted(build_fails - reported_build_paths):
        short_pkg = short_package(import_path, module_path)
        build_lines = messages(build_output.get(import_path, []))
        lines.append(import_path)
        lines.append("    build failed")
        lines += ["    " + line for line in build_lines[-OUTPUT_LINES:]]
        file_path, line_no = extract_location(build_lines, import_path, module_path, cwd)
        msg_parts = [f"Package: {import_path}", "Failure: build failed"]
        snippet = _annotation_snippet(build_lines)
        if snippet:
            msg_parts.extend(snippet)
        annotations.append(
            FailureAnnotation(
                title=f"Go build failed: {short_pkg}",
                message="\n".join(msg_parts),
                file=file_path,
                line=line_no,
            )
        )

    if not lines and exit_code != 0:
        lines.append(f"go test exited with status {exit_code} without structured test failure events")
        for line in parsed.non_json_lines[-OUTPUT_LINES:]:
            lines.append("    " + line)
        msg_parts = [f"go test exited with status {exit_code} without structured test failure events."]
        if parsed.non_json_lines:
            msg_parts.extend(parsed.non_json_lines[-ANNOTATION_OUTPUT_LINES:])
        annotations.append(
            FailureAnnotation(
                title=f"Go test failed (exit {exit_code})",
                message="\n".join(msg_parts),
            )
        )

    return lines, cap_annotations(annotations)


def report(runs, fails, results, output, package_output, rerun):
    parsed = ParsedEvents(
        runs=runs,
        fails=fails,
        results=results,
        output=output,
        package_output=package_output,
    )
    lines, _ = analyze(parsed, rerun=rerun)
    return lines


def _parse_args(argv):
    if len(argv) < 2:
        sys.exit(__doc__)
    path = argv[1]
    rerun = False
    exit_code = 0
    i = 2
    while i < len(argv):
        arg = argv[i]
        if arg == "--rerun":
            rerun = True
            i += 1
        elif arg == "--exit-code":
            if i + 1 >= len(argv):
                sys.exit("error: --exit-code requires an integer value")
            try:
                exit_code = int(argv[i + 1])
            except ValueError:
                sys.exit(f"error: invalid --exit-code value: {argv[i + 1]}")
            i += 2
        elif arg.startswith("--exit-code="):
            raw = arg.split("=", 1)[1]
            try:
                exit_code = int(raw)
            except ValueError:
                sys.exit(f"error: invalid --exit-code value: {raw}")
            i += 1
        else:
            sys.exit(f"error: unknown argument: {arg}")
    return path, rerun, exit_code


def main(argv):
    if hasattr(sys.stdout, "reconfigure"):
        try:
            sys.stdout.reconfigure(encoding="utf-8", errors="replace")
        except Exception:
            pass
    path, rerun, exit_code = _parse_args(argv)
    lines, annotations = analyze(load_events(path), rerun=rerun, exit_code=exit_code)
    if not lines:
        print("All tests passed.")
        return 0
    text = "\n".join(lines)
    print(text)
    for annotation in annotations:
        print(format_error_annotation(annotation))
    if os.environ.get("GITHUB_STEP_SUMMARY"):
        with open(os.environ["GITHUB_STEP_SUMMARY"], "a", encoding="utf-8") as summary:
            summary.write("\n```\n" + text + "\n```\n\n")
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv))