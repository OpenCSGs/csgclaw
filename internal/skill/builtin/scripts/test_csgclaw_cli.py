import contextlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "embed/csgclaw/scripts"))
import csgclaw_cli as cli


def response(data=None, error=""):
    return subprocess.CompletedProcess([], int(bool(error)), json.dumps(data), error)


class HelperTest(unittest.TestCase):
    def setUp(self):
        directory = tempfile.TemporaryDirectory()
        self.addCleanup(directory.cleanup)
        self.root = Path(directory.name)
        for target, name, value in [(cli, "state_dir", self.root), (cli, "find_cli", "cli"),
                                    (cli.time, "sleep", None)]:
            mock = patch.object(target, name, return_value=value)
            mock.start()
            self.addCleanup(mock.stop)

    def invoke(self, args, responses, expected=0):
        output = io.StringIO()
        with patch.object(sys, "argv", ["helper", *args]), contextlib.redirect_stdout(output), \
                patch.object(subprocess, "run", side_effect=responses):
            self.assertEqual(cli.main(), expected)
        return output.getvalue()

    def test_manager_preflight_skips_worker_logs(self):
        worker = {"id": "worker", "runtime": {"name": "codex", "state": "running"},
                  "model_config": {"model_id": "m", "model_provider_id": "p"}}
        with patch.dict(cli.os.environ, {"CSGCLAW_CALLER_AGENT_ID": "agent-manager"}):
            result = self.invoke(["preflight-agent", "--id", "worker"], [response(worker)])
        checks = json.loads(result)["agents"][0]["checks"]
        self.assertFalse(checks["logs_checked"])
        self.assertIsNone(checks["fatal_or_model_log_error"])

    def test_token(self):
        with patch.object(subprocess, "run") as run:
            cli.run_cli(["room", "list"], token="dummy")
            self.assertNotIn("dummy", run.call_args.args[0])
            self.assertEqual(run.call_args.kwargs["env"]["CSGCLAW_ACCESS_TOKEN"], "dummy")

    def test_room_cache(self):
        room = {"custom_title": True, "messages": [{"content": "private"}]}
        self.invoke(["rooms", "--refresh"], [response([room])])
        index = cli.rooms_index_path()
        self.assertEqual(index.stat().st_mode & 0o777, 0o600)
        self.assertEqual(list(self.root.iterdir()), [index])
        self.assertNotIn("private", index.read_text())
        self.assertEqual(cli.load_room_index()[0][0]["title"], "")
        self.invoke(["rooms", "--refresh"], [response([])])
        self.assertEqual(json.loads(self.invoke(["rooms"], []))["total"], 0)

    def test_cache_scope(self):
        a, b = "https://a.invalid", "https://b.invalid"
        room = {"id": "room", "members": ["user"], "member_names": ["Alice"]}
        (self.root / "rooms-index.json").write_text(json.dumps({"rooms": [room]}))
        with patch.dict(cli.os.environ, {"CSGCLAW_BASE_URL": b, "CSGCLAW_ACCESS_TOKEN": "other",
                                         "CSGCLAW_CALLER_AGENT_ID": "caller"}):
            self.assertEqual(cli.load_room_index(), ([], {}))
            self.invoke(["rooms", "--refresh", "--endpoint", a, "--token", "dummy"], [response([room])])
            cli.write_state({"room_count": 1}, a, "dummy")
            for endpoint, token in [(b, "dummy"), (a, "other"), (None, None)]:
                self.assertEqual(cli.room_sender_names("room", endpoint, token), {})
                self.assertIsNone(cli.read_state(endpoint, token))
            cli.os.environ.update(CSGCLAW_BASE_URL=a, CSGCLAW_ACCESS_TOKEN="dummy")
            self.assertEqual(cli.room_sender_names("room", None, None), {"user": "Alice"})
            self.assertEqual(cli.read_state()["room_count"], 1)
            self.assertEqual(json.loads(self.invoke(["rooms"], []))["total"], 1)
            cli.os.environ["CSGCLAW_CALLER_AGENT_ID"] = "another"
            self.assertEqual(cli.load_room_index(), ([], {}))
        for path in self.root.iterdir():
            self.assertNotIn("dummy", path.name + path.read_text())

    def test_resolve_empty_index(self):
        self.invoke(["rooms", "--refresh"], [response([])])
        result = self.invoke(["resolve", "room"], [], 1)
        self.assertEqual(json.loads(result)["count"], 0)
        result = self.invoke(["resolve", "room", "--refresh"], [response([{"id": "new"}])])
        self.assertEqual(json.loads(result)["matches"][0]["id"], "new")

    def test_monitor_status_beats_result(self):
        polls = [response({"status": status, "result": "task not found HTTP 503"})
                 for status in ("in_progress", "completed")]
        result = json.loads(self.invoke(["monitor-task", "--task", "t"], polls))
        self.assertEqual([e["classification"]["kind"] for e in result["events"]], ["working", "completed"])
        self.assertTrue(result["terminal"])
        self.assertEqual(cli.classify_task("completed", "task not found")["kind"], "completed")

    def test_monitor_deadline(self):
        clock = [0.0]

        def poll(*args, **kwargs):
            self.assertEqual(kwargs["timeout"], 2)
            clock[0] += 0.5
            return response({"status": "in_progress"})

        def sleep(seconds):
            self.assertEqual(seconds, 1.5)
            clock[0] += seconds

        with patch.object(cli.time, "monotonic", side_effect=lambda: clock[0]), \
                patch.object(cli.time, "sleep", side_effect=sleep):
            output = self.invoke(["monitor-task", "--task", "t", "--timeout", "2"], poll, 1)
        result = json.loads(output)
        self.assertEqual(result["classification"]["kind"], "monitoring_timeout")
        self.assertEqual(result["attempts"], 1)
        self.assertFalse(result["terminal"])
        self.assertEqual(result["elapsed_seconds"], 2)

    def test_monitor_recovers(self):
        errors = [response(error="HTTP 429"), response(error="HTTP 507"),
                  subprocess.TimeoutExpired("cli", 45)]
        polls = errors + [response({"status": "running"})] + errors + [response({"status": "completed"})]
        result = self.invoke(["monitor-task", "--task", "t"], polls)
        self.assertEqual(json.loads(result)["attempts"], 8)

    def test_monitor_stops(self):
        for error, count in [("connection reset by peer", 4), ("unauthorized", 1), ("task t not found", 1)]:
            result = self.invoke(["monitor-task", "--task", "t"], [response(error=error)] * count, 1)
            summary = json.loads(result)
            self.assertEqual(summary["attempts"], count)
            self.assertFalse(summary["terminal"])
            self.assertFalse(summary["classification"]["terminal"])
            self.assertEqual(summary["status"], "unreachable")
            if count == 4:
                self.assertEqual(summary["classification"]["action"], "continue_monitoring")

    def test_chat_stream(self):
        def poll(text, status, kind="activity"):
            metadata = {"csgclaw": {"delivery_kind": kind, "turn_progress": {"status": status}}}
            return response([{"id": "m", "content": text, "metadata": metadata}])

        for kind in ("activity", "final"):
            polls = [response([]), poll("\u200b", "running"), poll("working", "running"),
                     poll("", "running"), poll("", "failed", kind)]
            result = self.invoke(["chat", "--room", "r", "--json"], polls, 1)
            self.assertEqual(json.loads(result.splitlines()[0])["content"], "working")
            self.assertEqual(json.loads(result.splitlines()[1])["status"], "failed")

        for status in ("failed", "canceled", "cancelled", "error", "completed", "succeeded"):
            with self.subTest(status=status):
                ok = status in {"completed", "succeeded"}
                polls = [response([]), poll("result", status, "final")]
                output = self.invoke(["chat", "--room", "r"], polls, 0 if ok else 1)
                result = json.loads(output.split("\n", 1)[1])
                self.assertEqual(result["ok"], ok)
                self.assertFalse(result["timed_out"])
                self.assertEqual(result["final"]["status"], status)


if __name__ == "__main__":
    unittest.main()
