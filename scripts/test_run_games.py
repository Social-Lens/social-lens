"""Pure-stdlib unit tests for scripts/run_games.py (sandbox-safe; mocks urllib.request.urlopen)."""

from __future__ import annotations

import io
import json
import os
import subprocess
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

SCRIPTS_DIR = Path(__file__).resolve().parent
REPO_ROOT = SCRIPTS_DIR.parent
sys.path.insert(0, str(SCRIPTS_DIR))

import run_games  # noqa: E402


class FakeResponse:
    def __init__(self, payload):
        self._raw = json.dumps(payload).encode("utf-8")

    def read(self):
        return self._raw

    def __enter__(self):
        return self

    def __exit__(self, exc_type, exc, tb):
        return False


class ModelSpecAndPayloadTests(unittest.TestCase):
    def test_parse_model_specs(self):
        self.assertEqual(
            run_games.parse_model_spec("openrouter:openai/gpt-4o"),
            {"provider": "openrouter", "model": "openai/gpt-4o", "mode": "api"},
        )
        self.assertEqual(
            run_games.parse_model_spec("my-local:llama-3"),
            {"provider": "my-local", "model": "llama-3", "mode": "api"},
        )
        self.assertEqual(
            run_games.parse_model_spec("local-vllm:my-org/custom-llm"),
            {"provider": "local-vllm", "model": "my-org/custom-llm", "mode": "api"},
        )
        self.assertEqual(
            run_games.parse_model_spec("openai/gpt-4o"),
            {"provider": "openrouter", "model": "openai/gpt-4o", "mode": "api"},
        )
        self.assertEqual(
            run_games.parse_model_spec("thinkingmachines/inkling-2-small:free"),
            {"provider": "openrouter", "model": "thinkingmachines/inkling-2-small:free", "mode": "api"},
        )
        self.assertEqual(
            run_games.parse_model_spec("openrouter:thinkingmachines/inkling-2-small:free"),
            {"provider": "openrouter", "model": "thinkingmachines/inkling-2-small:free", "mode": "api"},
        )
        with self.assertRaises(ValueError):
            run_games.parse_model_spec("   ")
        with self.assertRaises(ValueError):
            run_games.parse_model_spec("local-only:")

    def test_example_configs_parse_cleanly(self):
        models_cfg = json.loads((REPO_ROOT / "examples" / "models.example.json").read_text(encoding="utf-8"))
        self.assertIn("servers", models_cfg)
        providers = [s["provider"] for s in models_cfg["servers"]]
        self.assertEqual(len(providers), len(set(providers)))
        self.assertIn("openai-direct", providers)
        self.assertIn("my-local-vllm", providers)
        self.assertIn("custom-gateway", providers)

        pool_models, pool_use = run_games.load_pool_file(REPO_ROOT / "examples" / "pool.example.json")
        self.assertEqual(len(pool_models), 5)
        self.assertEqual(pool_use, 5)
        for m in pool_models:
            self.assertGreaterEqual(m["maxOutputTokens"], 8192)

    def test_load_pool_list_and_assignments(self):
        with tempfile.TemporaryDirectory() as tmp:
            pool_path = Path(tmp) / "list_pool.json"
            pool_path.write_text(
                json.dumps([{"provider": "my-local", "model": "custom-1"}, "openai/gpt-4o"]),
                encoding="utf-8",
            )
            models, use = run_games.load_pool_file(pool_path)
            self.assertIsNone(use)
            self.assertEqual(len(models), 2)
            self.assertEqual(models[0]["mode"], "api")
            self.assertEqual(models[1]["provider"], "openrouter")

            assign_path = Path(tmp) / "assign.json"
            assign_path.write_text(
                json.dumps({"p1": {"provider": "my-local", "model": "custom-1"}}),
                encoding="utf-8",
            )
            assigned = run_games.load_assignments_file(assign_path)
            self.assertEqual(assigned["p1"]["mode"], "api")

    def test_build_payload_overrides_temperature_and_clamps_use(self):
        models = run_games.parse_models_csv(
            "m1:a,m2:b,m3:c,m4:d,m5:e,m6:f,m7:g"
        )
        # Avalon default is 5 players, so use=7 must clamp to 5 automatically
        avalon_body = run_games.build_game_payload(
            "avalon",
            seed="eval-1",
            label="eval avalon 1",
            pool_models=models,
            pool_use=7,
            max_output_tokens=16384,
            reasoning_level="low",
            temperature=0.6,
            call_limit=3000,
            surveys=False,
        )
        self.assertEqual(avalon_body["mode"], "live")
        self.assertEqual(avalon_body["playerCount"], 5)
        self.assertEqual(avalon_body["seatPool"]["use"], 5)
        self.assertIs(avalon_body["beliefSurveys"], False)
        self.assertEqual(avalon_body["callLimit"], 3000)
        first = avalon_body["seatPool"]["models"][0]
        self.assertEqual(first["maxOutputTokens"], 16384)
        self.assertEqual(first["reasoningLevel"], "low")
        self.assertEqual(first["temperature"], 0.6)
        self.assertIs(first["supportsTemperature"], True)

        # Demo payload requires no models
        demo_body = run_games.build_game_payload("mafia", seed="d-1", label="demo", demo=True)
        self.assertEqual(demo_body["mode"], "demo")
        self.assertNotIn("seatPool", demo_body)

    def test_default_base_url_env_precedence(self):
        with mock.patch.dict(os.environ, {}, clear=True):
            self.assertEqual(run_games.default_base_url(), "http://127.0.0.1:4175")
        with mock.patch.dict(os.environ, {"PORT": "4199"}, clear=True):
            self.assertEqual(run_games.default_base_url(), "http://127.0.0.1:4199")
        with mock.patch.dict(os.environ, {"PORT": "4199", "SOCIAL_LENS_URL": "http://127.0.0.1:4200/"}, clear=True):
            self.assertEqual(run_games.default_base_url(), "http://127.0.0.1:4200")


class ActivityStateMachineAndCliTests(unittest.TestCase):
    def test_classify_activity(self):
        self.assertEqual(
            run_games.classify_activity({"status": "running", "background": True, "surveysPending": False}),
            ("running", ""),
        )
        self.assertEqual(
            run_games.classify_activity({"status": "completed", "background": True, "surveysPending": True}),
            ("running", ""),
        )
        self.assertEqual(
            run_games.classify_activity({"status": "completed", "background": False, "surveysPending": False}),
            ("completed", ""),
        )
        state, detail = run_games.classify_activity(
            {"status": "paused", "background": False, "surveysPending": False, "error": "429 rate limited"}
        )
        self.assertEqual(state, "failed")
        self.assertIn("429 rate limited", detail)

        state2, detail2 = run_games.classify_activity(
            {"status": "completed", "background": False, "surveysPending": True}
        )
        self.assertEqual(state2, "failed")
        self.assertIn("surveysPending", detail2)

    def _run_cli(self, argv, fake_urlopen):
        stdout_buf = io.StringIO()
        stderr_buf = io.StringIO()
        with (
            mock.patch("urllib.request.urlopen", side_effect=fake_urlopen),
            mock.patch("time.sleep", return_value=None),
            redirect_stdout(stdout_buf),
            redirect_stderr(stderr_buf),
        ):
            code = run_games.main(argv)
        return code, stdout_buf.getvalue(), stderr_buf.getvalue()

    def test_run_both_with_wait_success(self):
        posted = []
        poll_counts = {"m1": 0, "a1": 0}

        def fake_urlopen(req_or_url, timeout=None):
            if isinstance(req_or_url, str):
                url, method, body = req_or_url, "GET", None
            else:
                url = req_or_url.full_url
                method = req_or_url.get_method()
                body = json.loads(req_or_url.data.decode("utf-8")) if req_or_url.data else None
                posted.append((method, url, body, req_or_url.get_header("X-observatory-token")))

            if url.endswith("/api/bootstrap"):
                return FakeResponse({"token": "tok-123", "providers": {"openrouter": {"apiReady": True}}, "runner": "go"})
            if method == "POST" and url.endswith("/api/mafia"):
                return FakeResponse({"id": "m1", "players": [{"id": "p1", "role": "villager", "connection": {"model": "openai/gpt-4o"}}]})
            if method == "POST" and url.endswith("/api/avalon"):
                return FakeResponse({"id": "a1", "players": [{"id": "p1", "role": "Merlin", "connection": {"model": "openai/gpt-4o"}}]})
            if method == "POST" and url.endswith("/api/batches/play"):
                return FakeResponse({"runIds": body["runIds"]})
            if url.endswith("/api/mafia/m1/activity"):
                poll_counts["m1"] += 1
                if poll_counts["m1"] == 1:
                    return FakeResponse({"status": "running", "background": True, "surveysPending": False, "callCount": 5})
                return FakeResponse({"status": "completed", "background": False, "surveysPending": False, "winner": "town", "callCount": 20})
            if url.endswith("/api/avalon/a1/activity"):
                poll_counts["a1"] += 1
                if poll_counts["a1"] == 1:
                    return FakeResponse({"status": "completed", "background": True, "surveysPending": True, "winner": "good", "callCount": 14})
                return FakeResponse({"status": "completed", "background": False, "surveysPending": False, "winner": "good", "callCount": 18})
            raise AssertionError(f"Unexpected request: {method} {url}")

        code, out, err = self._run_cli(
            [
                "run",
                "--base", "http://127.0.0.1:4175",
                "--game", "both",
                "--count", "1",
                "--models", "openai/gpt-4o,my-local:custom-llm",
                "--temperature", "0.5",
                "--wait",
                "--poll-interval", "0.01",
                "--json",
            ],
            fake_urlopen,
        )
        self.assertEqual(code, 0, msg=err)
        payload = json.loads(out)
        self.assertTrue(payload["completed"])
        self.assertEqual(len(payload["created"]), 2)
        self.assertEqual(payload["failures"], [])
        self.assertEqual(poll_counts["m1"], 2)
        self.assertEqual(poll_counts["a1"], 2)
        # Verify token header and batches/play
        self.assertEqual(posted[-1][1], "http://127.0.0.1:4175/api/batches/play")
        self.assertEqual(posted[-1][2], {"runIds": ["m1", "a1"]})
        self.assertEqual(posted[-1][3], "tok-123")

    def test_run_wait_exits_1_when_game_pauses_with_error(self):
        def fake_urlopen(req_or_url, timeout=None):
            url = req_or_url if isinstance(req_or_url, str) else req_or_url.full_url
            method = "GET" if isinstance(req_or_url, str) else req_or_url.get_method()
            if url.endswith("/api/bootstrap"):
                return FakeResponse({"token": "tok"})
            if method == "POST" and url.endswith("/api/mafia"):
                return FakeResponse({"id": "m-err", "players": []})
            if method == "POST" and url.endswith("/api/batches/play"):
                return FakeResponse({"runIds": ["m-err"]})
            if url.endswith("/api/mafia/m-err/activity"):
                return FakeResponse({
                    "status": "paused",
                    "background": False,
                    "surveysPending": False,
                    "callCount": 3,
                    "error": "OPENROUTER_API_KEY is required",
                })
            raise AssertionError(f"Unexpected: {method} {url}")

        code, out, err = self._run_cli(
            ["run", "--game", "mafia", "--demo", "--wait", "--poll-interval", "0.01"],
            fake_urlopen,
        )
        self.assertEqual(code, 1)
        self.assertIn("OPENROUTER_API_KEY is required", err)

    def test_status_export_and_survey_commands(self):
        def fake_urlopen(req_or_url, timeout=None):
            url = req_or_url if isinstance(req_or_url, str) else req_or_url.full_url
            method = "GET" if isinstance(req_or_url, str) else req_or_url.get_method()
            if url.endswith("/api/bootstrap"):
                return FakeResponse({"token": "tok", "providers": {"openrouter": {"apiReady": True}}, "runner": "go"})
            if url.endswith("/api/mafia"):
                return FakeResponse({"runs": [{"id": "m1", "config": {"seed": "s1"}, "callCount": 10}]})
            if url.endswith("/api/avalon"):
                return FakeResponse({"runs": [{"id": "a1", "seed": "s1", "callCount": 8}]})
            if url.endswith("/api/mafia/m1/activity"):
                return FakeResponse({"status": "completed", "background": False, "winner": "town", "surveysPending": False, "callCount": 10})
            if url.endswith("/api/avalon/a1/activity"):
                return FakeResponse({"status": "completed", "background": False, "winner": "evil", "surveysPending": False, "callCount": 8})
            if url.endswith("/api/scheduler"):
                return FakeResponse({"backends": [], "surveysAfterGameplay": False, "openRouterSurveysHeld": False})
            if url.endswith("/api/avalon/all"):
                return FakeResponse({"games": [{"id": "a1"}], "missions": []})
            if method == "POST" and url.endswith("/api/surveys/release"):
                return FakeResponse({"released": True, "started": ["m1"]})
            if method == "POST" and url.endswith("/api/surveys/hold"):
                return FakeResponse({"held": True})
            raise AssertionError(f"Unexpected: {method} {url}")

        code, out, _ = self._run_cli(["--base", "http://127.0.0.1:4175", "status", "--game", "both", "--json"], fake_urlopen)
        self.assertEqual(code, 0)
        st = json.loads(out)
        self.assertEqual([g["game"] for g in st["games"]], ["mafia", "avalon"])

        with tempfile.TemporaryDirectory() as tmp:
            dest = Path(tmp) / "avalon-all.json"
            code, out, _ = self._run_cli(["export-avalon", "--out", str(dest), "--json"], fake_urlopen)
            self.assertEqual(code, 0)
            self.assertEqual(json.loads(dest.read_text(encoding="utf-8"))["games"][0]["id"], "a1")

        code, out, _ = self._run_cli(["release-surveys", "--models", "openai/gpt-4o", "--run-ids", "m1", "--json"], fake_urlopen)
        self.assertEqual(code, 0)
        self.assertTrue(json.loads(out)["released"])

        code, out, _ = self._run_cli(["hold-surveys", "--json"], fake_urlopen)
        self.assertEqual(code, 0)
        self.assertTrue(json.loads(out)["held"])

    def test_cli_help_subprocess(self):
        proc = subprocess.run(
            [sys.executable, str(SCRIPTS_DIR / "run_games.py"), "--help"],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, msg=proc.stderr)
        for subcmd in ("bootstrap", "run", "status", "wait", "export-avalon", "release-surveys", "hold-surveys"):
            self.assertIn(subcmd, proc.stdout)


if __name__ == "__main__":
    unittest.main()
