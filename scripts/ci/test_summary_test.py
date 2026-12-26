#!/usr/bin/env python3
"""Unit tests for scripts/ci/test-summary.py."""
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import tempfile
import unittest
from unittest import mock

_SCRIPT_PATH = pathlib.Path(__file__).resolve().parent / "test-summary.py"
_SPEC = importlib.util.spec_from_file_location("test_summary", _SCRIPT_PATH)
test_summary = importlib.util.module_from_spec(_SPEC)
_SPEC.loader.exec_module(test_summary)


def _jsonl(*events):
    return "\n".join(json.dumps(e) for e in events) + "\n"


class TestSummaryAnnotations(unittest.TestCase):
    def _run_main(self, content, extra_args=None, summary_file=None):
        with tempfile.NamedTemporaryFile("w", encoding="utf-8", suffix=".json", delete=False) as f:
            f.write(content)
            path = f.name
        try:
            argv = ["test-summary.py", path] + (extra_args or [])
            stdout = io.StringIO()
            env_patch = {}
            if summary_file is not None:
                env_patch["GITHUB_STEP_SUMMARY"] = summary_file
            with mock.patch.dict(os.environ, env_patch, clear=False):
                if summary_file is None:
                    os.environ.pop("GITHUB_STEP_SUMMARY", None)
                with contextlib.redirect_stdout(stdout):
                    code = test_summary.main(argv)
            return code, stdout.getvalue()
        finally:
            os.unlink(path)

    def test_passing_tests_emit_no_error_annotations(self):
        data = _jsonl(
            {"Action": "run", "Package": "github.com/XGrin/Shoal/internal/engine", "Test": "TestOK"},
            {"Action": "output", "Package": "github.com/XGrin/Shoal/internal/engine", "Test": "TestOK", "Output": "=== RUN   TestOK\n"},
            {"Action": "pass", "Package": "github.com/XGrin/Shoal/internal/engine", "Test": "TestOK"},
            {"Action": "pass", "Package": "github.com/XGrin/Shoal/internal/engine"},
        )
        code, out = self._run_main(data)
        self.assertEqual(code, 0)
        self.assertEqual(out.strip(), "All tests passed.")
        self.assertNotIn("::error", out)

    def test_normal_test_failure_and_step_summary(self):
        pkg = "github.com/XGrin/Shoal/internal/engine"
        data = _jsonl(
            {"Action": "run", "Package": pkg, "Test": "TestSession"},
            {"Action": "run", "Package": pkg, "Test": "TestSession/sub_a"},
            {"Action": "output", "Package": pkg, "Test": "TestSession/sub_a", "Output": "    session_test.go:42: expected 1, got 2\n"},
            {"Action": "fail", "Package": pkg, "Test": "TestSession/sub_a"},
            {"Action": "output", "Package": pkg, "Test": "TestSession", "Output": "--- FAIL: TestSession (0.01s)\n"},
            {"Action": "fail", "Package": pkg, "Test": "TestSession"},
            {"Action": "output", "Package": pkg, "Output": f"FAIL\t{pkg}\t0.020s\n"},
            {"Action": "fail", "Package": pkg},
        )
        with tempfile.NamedTemporaryFile("w+", encoding="utf-8", delete=False) as summary:
            summary_path = summary.name
        try:
            code, out = self._run_main(data, summary_file=summary_path)
            self.assertEqual(code, 1)
            error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
            self.assertEqual(len(error_lines), 1)
            err = error_lines[0]
            self.assertIn("file=internal/engine/session_test.go", err)
            self.assertIn("line=42", err)
            self.assertIn("title=Go test failed%3A internal/engine TestSession", err)
            self.assertIn(f"Package: {pkg}", err)
            self.assertIn("Test: TestSession (failed 1 of 1 runs); subtests: sub_a (1/1)", err)
            self.assertIn("session_test.go:42: expected 1, got 2", err)

            with open(summary_path, encoding="utf-8") as sf:
                summary_text = sf.read()
            self.assertIn(pkg, summary_text)
            self.assertIn("TestSession: failed 1 of 1 runs", summary_text)
            self.assertNotIn("::error", summary_text)
        finally:
            os.unlink(summary_path)

    def test_package_build_failure_annotation(self):
        pkg = "github.com/XGrin/Shoal/internal/ui"
        data = _jsonl(
            {"ImportPath": pkg, "Action": "build-output", "Output": f"# {pkg}\n"},
            {"ImportPath": pkg, "Action": "build-output", "Output": "internal/ui/view.go:88:12: undefined: missingSymbol\n"},
            {"ImportPath": pkg, "Action": "build-fail"},
            {"Action": "output", "Package": pkg, "Output": f"FAIL\t{pkg} [build failed]\n"},
            {"Action": "fail", "Package": pkg, "FailedBuild": pkg},
        )
        code, out = self._run_main(data)
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 1)
        err = error_lines[0]
        self.assertIn("file=internal/ui/view.go", err)
        self.assertIn("line=88", err)
        self.assertIn("title=Go build failed%3A internal/ui", err)
        self.assertIn("Failure: build failed", err)
        self.assertIn("undefined: missingSymbol", err)

    def test_timeout_or_panic_crash_annotation(self):
        pkg = "github.com/XGrin/Shoal/internal/transport"
        data = _jsonl(
            {"Action": "run", "Package": pkg, "Test": "TestHang"},
            {"Action": "output", "Package": pkg, "Test": "TestHang", "Output": "panic: test timed out after 5m0s\n"},
            {"Action": "output", "Package": pkg, "Output": f"FAIL\t{pkg}\t300.000s\n"},
            {"Action": "fail", "Package": pkg},
        )
        code, out = self._run_main(data)
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 1)
        err = error_lines[0]
        self.assertIn("title=Go test crashed%3A internal/transport TestHang", err)
        self.assertIn("test binary exited before a result was reported (0 of 1 runs finished)", err)
        self.assertIn("panic: test timed out after 5m0s", err)

    def test_package_level_failure_without_test_annotation(self):
        pkg = "github.com/XGrin/Shoal/internal/storage"
        data = _jsonl(
            {"Action": "output", "Package": pkg, "Output": "TestMain setup failed: cannot open db\n"},
            {"Action": "output", "Package": pkg, "Output": f"FAIL\t{pkg}\t0.005s\n"},
            {"Action": "fail", "Package": pkg},
        )
        code, out = self._run_main(data)
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 1)
        err = error_lines[0]
        self.assertIn("title=Go package failed%3A internal/storage", err)
        self.assertIn("Failure: package-level failure", err)
        self.assertIn("TestMain setup failed: cannot open db", err)

    def test_rerun_reproduces_vs_intermittent(self):
        pkg = "github.com/XGrin/Shoal/internal/client"
        data = _jsonl(
            {"Action": "run", "Package": pkg, "Test": "TestAlwaysFails"},
            {"Action": "output", "Package": pkg, "Test": "TestAlwaysFails", "Output": "    client_test.go:10: boom\n"},
            {"Action": "fail", "Package": pkg, "Test": "TestAlwaysFails"},
            {"Action": "run", "Package": pkg, "Test": "TestFlaky"},
            {"Action": "output", "Package": pkg, "Test": "TestFlaky", "Output": "    client_test.go:20: race\n"},
            {"Action": "fail", "Package": pkg, "Test": "TestFlaky"},
            {"Action": "fail", "Package": pkg},
        )
        rerun_events = _jsonl(
            {"Action": "run", "Package": pkg, "Test": "TestAlwaysFails"},
            {"Action": "fail", "Package": pkg, "Test": "TestAlwaysFails"},
            {"Action": "run", "Package": pkg, "Test": "TestFlaky"},
            {"Action": "pass", "Package": pkg, "Test": "TestFlaky"},
            {"Action": "fail", "Package": pkg},
        )
        fake_rerun = (test_summary.parse(rerun_events.splitlines()), 1)
        with mock.patch.object(test_summary, "rerun_failed", return_value=fake_rerun) as rerun_mock:
            code, out = self._run_main(data, extra_args=["--rerun"])
            rerun_mock.assert_called_once()
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 2)
        self.assertIn("[reproduces]", error_lines[0])
        self.assertIn("Rerun: reproduces", error_lines[0])
        self.assertIn("[intermittent]", error_lines[1])
        self.assertIn("Rerun: intermittent (passed when run again)", error_lines[1])

    def test_escaping_special_characters(self):
        ann = test_summary.FailureAnnotation(
            title="Test: 100%, a:b,c\nline2\r",
            message="100% failed\r\nsecond line\nthird",
            file="internal/foo,bar:1/a%b.go",
            line=7,
        )
        formatted = test_summary.format_error_annotation(ann)
        self.assertNotIn("\n", formatted)
        self.assertNotIn("\r", formatted)
        self.assertTrue(
            formatted.startswith(
                "::error file=internal/foo%2Cbar%3A1/a%25b.go,line=7,"
                "title=Test%3A 100%25%2C a%3Ab%2Cc%0Aline2%0D::"
            )
        )
        self.assertTrue(formatted.endswith("::100%25 failed%0D%0Asecond line%0Athird"))

    def test_cap_annotations_at_ten(self):
        pkg = "github.com/XGrin/Shoal/internal/daemon"
        events = []
        for i in range(13):
            name = f"TestFail{i:02d}"
            events.append({"Action": "run", "Package": pkg, "Test": name})
            events.append({"Action": "output", "Package": pkg, "Test": name, "Output": f"    daemon_test.go:{i + 1}: fail {i}\n"})
            events.append({"Action": "fail", "Package": pkg, "Test": name})
        events.append({"Action": "fail", "Package": pkg})

        code, out = self._run_main(_jsonl(*events))
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 10)
        self.assertIn("TestFail00", error_lines[0])
        self.assertIn("TestFail08", error_lines[8])
        self.assertIn("title=And 4 more Go test failure(s)", error_lines[9])
        self.assertIn("Showing first 9 of 13 failures", error_lines[9])
        self.assertIn("TestFail09", error_lines[9])
        self.assertIn("TestFail12", error_lines[9])

    def test_message_truncation(self):
        long_msg = "x" * (test_summary.MAX_ANNOTATION_MESSAGE_LEN + 500)
        ann = test_summary.FailureAnnotation(title="Long failure", message=long_msg)
        formatted = test_summary.format_error_annotation(ann)
        body = formatted.split("::", 2)[2]
        self.assertEqual(len(body), test_summary.MAX_ANNOTATION_MESSAGE_LEN)
        self.assertTrue(body.endswith("..."))

    def test_nonzero_exit_code_without_json_events(self):
        code, out = self._run_main("go: cannot find main module\n", extra_args=["--exit-code", "2"])
        self.assertEqual(code, 1)
        error_lines = [line for line in out.splitlines() if line.startswith("::error ")]
        self.assertEqual(len(error_lines), 1)
        self.assertIn("title=Go test failed (exit 2)", error_lines[0])
        self.assertIn("go: cannot find main module", error_lines[0])


if __name__ == "__main__":
    unittest.main()
