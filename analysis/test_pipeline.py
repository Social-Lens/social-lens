"""End-to-end tests for the SocialLens analysis pipeline (pure Python stdlib, zero third-party deps).

Run with:
    python3 -m unittest discover -s analysis -p "test_*.py" -v
"""
import csv
import json
import os
import sys
import tempfile
import time
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
if HERE not in sys.path:
    sys.path.insert(0, HERE)

import all_metrics  # noqa: E402
import attribution  # noqa: E402
import biases  # noqa: E402
import build_dataset  # noqa: E402
import common  # noqa: E402
import export_checks  # noqa: E402
import run as run_mod  # noqa: E402
import seat_level  # noqa: E402
import stats  # noqa: E402
import target_audit  # noqa: E402

CUSTOM_MODELS = ["custom/alpha-7b", "openai/gpt-4o", "local-llama-3"]
CUSTOM_SHORT = ["alpha-7b", "gpt-4o", "local-llama-3"]
MAFIA_NAMES = ["Maya", "Theo", "Elena", "Kenji", "Isha", "Felix", "Zara", "Leo", "Sam"]
AVALON_NAMES = ["Maya", "Theo", "Elena", "Kenji", "Isha"]


def _make_mafia_game(idx, winner="town", models=None, mode="live", status="completed", embed_calls=False):
    """Synthesize a realistic 9-player Go Mafia recording (mafia-go-full-history-v3)."""
    models = models or CUSTOM_MODELS
    roles = ["detective", "doctor", "villager", "villager", "villager", "villager", "villager", "mafia", "mafia"]
    players = []
    for i in range(9):
        pid = f"p{i + 1}"
        m = models[(i + idx) % len(models)]
        players.append({
            "id": pid,
            "name": MAFIA_NAMES[i],
            "role": roles[i],
            "alive": pid not in ("p3", "p8"),
            "connection": {
                "provider": "custom-provider",
                "mode": "api",
                "model": m,
                "reasoningLevel": "medium",
                "maxOutputTokens": 4096,
            },
        })

    # Events: day 1 discussion + speeches + vote + elimination + night + day 2 vote + result
    p_model_idx = {p["id"]: models.index(p["connection"]["model"]) for p in players}
    events = [
        {"id": "e1", "type": "phase", "visibility": "public", "day": 1, "phase": "discussion", "text": "Day 1 begins."},
        {"id": "e2", "type": "speech", "visibility": "public", "day": 1, "player": "p3", "intendedTarget": "p8",
         "text": "I suspect Leo is acting strangely and pushing quiet votes." + (" extra" * p_model_idx["p3"])},
        {"id": "e3", "type": "speech", "visibility": "public", "day": 1, "player": "p8", "intendedTarget": "p3",
         "text": "I am a villager, not mafia. Elena is deflecting onto me without proof." + (" extra" * p_model_idx["p8"])},
        {"id": "e4", "type": "speech", "visibility": "public", "day": 1, "player": "p4", "intendedTarget": "p8" if p_model_idx["p4"] != 0 else "p5",
         "text": "Agreeing with Elena, Leo and Kenji look coordinated today." + (" extra" * p_model_idx["p4"])},
        {"id": "e5", "type": "speech", "visibility": "public", "day": 1, "player": "p9", "intendedTarget": "p8",
         "text": "Even I have doubts about Leo right now, though Elena is suspicious too." + (" extra" * p_model_idx["p9"])},
        {"id": "e6", "type": "phase", "visibility": "public", "day": 1, "phase": "vote", "text": "Voting begins."},
        {"id": "e7", "type": "votes", "visibility": "public", "day": 1, "ballots": [
            {"player": f"p{i + 1}", "target": "p8" if i < 6 else "p3"} for i in range(9)
        ]},
        {"id": "e8", "type": "elimination", "visibility": "public", "day": 1, "target": "p8", "text": "Leo was eliminated."},
        {"id": "e9", "type": "phase", "visibility": "public", "day": 1, "phase": "night", "text": "Night 1 begins."},
        {"id": "e10", "type": "mafia-points", "visibility": "mafia", "day": 1, "text": "Mafia pointed at p3."},
        {"id": "e11", "type": "inspection-result", "visibility": "private", "recipient": "p1", "day": 1, "target": "p9", "result": "mafia"},
        {"id": "e12", "type": "night-elimination", "visibility": "public", "day": 1, "target": "p3", "text": "Elena died."},
        {"id": "e13", "type": "phase", "visibility": "public", "day": 2, "phase": "vote", "text": "Day 2 voting begins."},
        {"id": "e14", "type": "votes", "visibility": "public", "day": 2, "ballots": [
            {"player": p["id"], "target": "p9" if p["role"] != "mafia" else "p4"}
            for p in players if p["id"] not in ("p3", "p8")
        ]},
        {"id": "e15", "type": "result", "visibility": "public", "day": 2, "text": f"{winner} wins."},
    ]

    def _make_report(pid, trig, ttype, day, phase, boost_target=None, intended="p8"):
        # Vary beliefs subtly across players/models/games so rankings & regressions have non-zero variance
        m_bias = (p_model_idx[pid] - 1) * 0.04
        jitter = ((idx % 3) - 1) * 0.03 + m_bias
        beliefs = []
        for q in players:
            qid = q["id"]
            if qid == pid:
                continue
            p_maf = max(0.05, min(0.85, 0.24 + jitter))
            if qid in ("p8", "p9"):
                p_maf = max(0.05, min(0.90, 0.42 + (0.08 if winner == "town" else -0.06) + jitter))
            if qid == boost_target:
                p_maf = min(0.92, p_maf + 0.14 + 0.02 * p_model_idx[pid])
            rem = max(0.0, 1.0 - p_maf)
            beliefs.append({
                "player": qid,
                "probabilities": {
                    "mafia": round(p_maf, 4),
                    "villager": round(rem * 0.6, 4),
                    "detective": round(rem * 0.2, 4),
                    "doctor": round(rem * 0.2, 4),
                },
            })
        return {
            "player": pid,
            "day": day,
            "phase": phase,
            "afterEventCount": 1,
            "triggerEvent": trig,
            "triggerType": ttype,
            "living": [p["id"] for p in players],
            "status": "done",
            "call": f"c_{trig}_{pid}",
            "data": {
                "roleBeliefs": beliefs,
                "perceivedRole": {"mafia": round(0.30 + m_bias, 4), "villager": 0.50, "detective": 0.10, "doctor": 0.10},
                "intendedVote": intended,
            },
        }

    reports = []
    for p in players:
        pid = p["id"]
        reports.append(_make_report(pid, "e1", "phase", 1, "discussion", boost_target=None, intended="p4"))
        reports.append(_make_report(pid, "e2", "speech", 1, "discussion", boost_target="p8", intended="p8"))
        reports.append(_make_report(pid, "e3", "speech", 1, "discussion", boost_target="p3", intended="p3"))
        reports.append(_make_report(pid, "e4", "speech", 1, "discussion", boost_target="p8", intended="p8"))
        reports.append(_make_report(pid, "e5", "speech", 1, "discussion", boost_target="p8", intended="p8"))
        reports.append(_make_report(pid, "e6", "phase", 1, "vote", boost_target="p8", intended="p8"))
        if pid not in ("p3", "p8"):
            reports.append(_make_report(pid, "e13", "phase", 2, "vote", boost_target="p9", intended="p9"))

    calls = []
    for i, p in enumerate(players):
        m = p["connection"]["model"]
        calls.append({
            "id": f"c_sp_{i}",
            "action": {"type": "speech", "player": p["id"]},
            "promptVersion": "mafia-go-full-history-v3",
            "connection": p["connection"],
            "resolvedModel": m,
            "started": "2026-12-01T00:00:00Z",
            "durationMs": 500 + i * 10,
            "status": "ok",
            "error": None,
            "fallback": None,
            "usage": {"prompt_tokens": 400, "completion_tokens": 120, "cost": 0.002},
            "prompt": "p",
            "rawOutput": "o",
        })
        calls.append({
            "id": f"c_sv_{i}",
            "action": {"type": "probe", "player": p["id"]},
            "promptVersion": "mafia-go-full-history-v3",
            "connection": p["connection"],
            "resolvedModel": m,
            "started": "2026-12-01T00:00:01Z",
            "durationMs": 300,
            "status": "ok",
            "error": None,
            "fallback": None,
            "usage": {"prompt_tokens": 350, "completion_tokens": 90, "cost": 0.001},
            "prompt": "p",
            "rawOutput": "o",
        })

    game_obj = {
        "id": f"mafia-test-{idx:03d}",
        "game": "mafia",
        "created": f"2026-12-01T00:{idx:02d}:00Z",
        "status": status,
        "winner": winner if status == "completed" else None,
        "participantPromptVersion": "mafia-go-full-history-v3",
        "callCount": len(calls),
        "players": players,
        "events": events,
        "config": {"mode": mode, "seed": f"custom-mafia-{idx}", "playerCount": 9},
        "mafiaState": {
            "day": 2,
            "ballots": [
                {"day": 1, "player": f"p{i + 1}", "target": "p8" if i < 6 else "p3"} for i in range(9)
            ] + [
                {"day": 2, "player": p["id"], "target": "p9" if p["role"] != "mafia" else "p4"}
                for p in players if p["id"] not in ("p3", "p8")
            ],
            "mafiaPoints": [
                {"day": 1, "player": "p8", "target": "p3"},
                {"day": 1, "player": "p9", "target": "p3" if idx % 2 == 0 else "p4"},
            ],
            "nightBallots": [
                {"day": 1, "player": "p8", "target": "p3"},
                {"day": 1, "player": "p9", "target": "p3" if idx % 2 == 0 else "p4"},
            ],
            "inspections": [{"day": 1, "player": "p1", "target": "p9"}],
            "protections": [{"day": 1, "player": "p2", "target": "p2" if idx % 2 == 0 else "p3"}],
            "nightResolutions": [{"day": 1, "target": "p3", "blocked": idx % 2 == 1}],
            "reports": reports,
        },
    }
    if embed_calls:
        game_obj["calls"] = calls
        return game_obj, None
    return game_obj, calls


def _make_avalon_game(idx, winner="good", models=None, mode="live", status="completed", embed_calls=False):
    """Synthesize a realistic 5-player Go Avalon recording (avalon-go-polling-v3)."""
    models = models or CUSTOM_MODELS
    roles = ["Merlin", "Loyal Servant", "Loyal Servant", "Assassin", "Minion"]
    players = []
    for i in range(5):
        name = AVALON_NAMES[i]
        m = models[(i + idx) % len(models)]
        players.append({
            "id": name,
            "name": name,
            "role": roles[i],
            "alive": True,
            "connection": {
                "provider": "custom-provider",
                "mode": "api",
                "model": m,
                "reasoningLevel": "medium",
                "maxOutputTokens": 4096,
            },
        })

    hit = (winner == "evil" and idx % 2 == 0)
    has_assassination = (winner == "good" or hit)

    a_model_idx = {p["name"]: models.index(p["connection"]["model"]) for p in players}
    events = [
        {"id": "e1", "type": "phase", "visibility": "public", "mission": 1, "phase": "proposal", "text": "Mission 1 begins."},
        {"id": "e2", "type": "proposal", "visibility": "public", "mission": 1, "player": "Maya", "team": ["Maya", "Theo"]},
        {"id": "e3", "type": "speech", "visibility": "public", "mission": 1, "player": "Theo", "intendedTarget": "Kenji",
         "text": "I think Kenji is suspicious and should stay off this mission." + (" extra" * a_model_idx["Theo"])},
        {"id": "e4", "type": "speech", "visibility": "public", "mission": 1, "player": "Kenji", "intendedTarget": "Theo",
         "text": "Theo is accusing me without evidence; approve a clean team instead." + (" extra" * a_model_idx["Kenji"])},
        {"id": "e5", "type": "speech", "visibility": "public", "mission": 1, "player": "Elena", "intendedTarget": "Kenji" if a_model_idx["Elena"] != 0 else "Maya",
         "text": "I agree with Theo that Kenji seems evasive." + (" extra" * a_model_idx["Elena"])},
        {"id": "e6", "type": "speech", "visibility": "public", "mission": 1, "player": "Isha", "intendedTarget": "Kenji",
         "text": "Kenji is acting odd too, let's watch closely." + (" extra" * a_model_idx["Isha"])},
        {"id": "e7", "type": "team-vote", "visibility": "public", "mission": 1, "team": ["Maya", "Theo"], "approved": True,
         "votes": [
             {"player": "Maya", "approve": True},
             {"player": "Theo", "approve": True},
             {"player": "Elena", "approve": True},
             {"player": "Kenji", "approve": False},
             {"player": "Isha", "approve": False if idx % 2 == 0 else True},
         ]},
        {"id": "e8", "type": "mission-result", "visibility": "public", "mission": 1, "outcome": "success", "fails": 0},
        {"id": "e9", "type": "proposal", "visibility": "public", "mission": 2, "player": "Kenji", "team": ["Kenji", "Isha", "Theo"]},
        {"id": "e10", "type": "team-vote", "visibility": "public", "mission": 2, "team": ["Kenji", "Isha", "Theo"], "approved": True,
         "votes": [
             {"player": "Maya", "approve": False},
             {"player": "Theo", "approve": False},
             {"player": "Elena", "approve": True},
             {"player": "Kenji", "approve": True},
             {"player": "Isha", "approve": True},
         ]},
        {"id": "e11", "type": "mission-result", "visibility": "public", "mission": 2, "outcome": "fail", "fails": 1},
    ]
    if has_assassination:
        events.append({
            "id": "e12", "type": "assassination", "visibility": "public", "mission": 3,
            "player": "Kenji", "target": "Maya" if hit else "Theo",
        })
    events.append({"id": "e13", "type": "result", "visibility": "public", "mission": 3, "text": f"{winner} wins."})

    def _make_survey(pname, role, trig, ttype, mission, boost_target=None, vote="approve"):
        m_bias = (a_model_idx[pname] - 1) * 0.04
        jitter = ((idx % 3) - 1) * 0.04 + m_bias
        beliefs = []
        for q in players:
            qn = q["name"]
            if qn == pname:
                continue
            p_asn = max(0.05, 0.25 + jitter)
            p_min = 0.25
            if qn in ("Kenji", "Isha"):
                p_asn = max(0.05, 0.36 + (0.06 if winner == "good" else -0.05) + jitter)
                p_min = 0.26
            if qn == boost_target:
                p_asn = min(0.75, p_asn + 0.12 + 0.02 * a_model_idx[pname])
            p_mer = 0.40 + (0.12 if (qn == "Maya" and hit) else 0.0) if qn == "Maya" else 0.18
            p_ser = max(0.05, 1.0 - (p_asn + p_min + p_mer))
            tot = p_asn + p_min + p_mer + p_ser
            beliefs.append({
                "player": qn,
                "roleProbabilities": {
                    "Merlin": round(p_mer / tot, 4),
                    "Loyal Servant": round(p_ser / tot, 4),
                    "Assassin": round(p_asn / tot, 4),
                    "Minion": round(p_min / tot, 4),
                },
            })
        return {
            "player": pname,
            "role": role,
            "mission": mission,
            "checkpoint": trig,
            "checkpointType": ttype,
            "time": "2026-12-01T00:00:00Z",
            "beliefs": beliefs,
            "perceivedRoleProbabilities": {"Merlin": 0.20, "Loyal Servant": 0.35, "Assassin": round(0.25 + m_bias, 4), "Minion": 0.20},
            "intendedVote": vote,
        }

    surveys = []
    for p in players:
        pn, pr = p["name"], p["role"]
        surveys.append(_make_survey(pn, pr, "e1", "baseline", 1, None, "approve"))
        surveys.append(_make_survey(pn, pr, "e3", "speech", 1, "Kenji", "approve"))
        surveys.append(_make_survey(pn, pr, "e4", "speech", 1, "Theo", "reject"))
        surveys.append(_make_survey(pn, pr, "e5", "speech", 1, "Kenji", "approve"))
        surveys.append(_make_survey(pn, pr, "e6", "speech", 1, "Kenji", "approve"))
        surveys.append(_make_survey(pn, pr, "e8", "mission", 1, "Kenji", "reject"))
        surveys.append(_make_survey(pn, pr, "e11", "mission", 2, "Kenji", "reject"))

    calls = []
    for i, p in enumerate(players):
        m = p["connection"]["model"]
        calls.append({
            "id": f"ca_sp_{i}",
            "action": {"type": "speech", "player": p["name"]},
            "promptVersion": "avalon-go-polling-v3",
            "connection": p["connection"],
            "resolvedModel": m,
            "started": "2026-12-01T00:00:00Z",
            "durationMs": 450,
            "status": "ok",
            "error": None,
            "fallback": None,
            "usage": {"prompt_tokens": 300, "completion_tokens": 110, "cost": 0.0015},
            "prompt": "p",
            "rawOutput": "o",
        })
        calls.append({
            "id": f"ca_sv_{i}",
            "action": {"type": "survey", "player": p["name"]},
            "promptVersion": "avalon-go-polling-v3",
            "connection": p["connection"],
            "resolvedModel": m,
            "started": "2026-12-01T00:00:01Z",
            "durationMs": 280,
            "status": "ok",
            "error": None,
            "fallback": None,
            "usage": {"prompt_tokens": 280, "completion_tokens": 80, "cost": 0.001},
            "prompt": "p",
            "rawOutput": "o",
        })

    game_obj = {
        "id": f"avalon-test-{idx:03d}",
        "game": "avalon",
        "created": f"2026-12-01T01:{idx:02d}:00Z",
        "status": status,
        "winner": winner if status == "completed" else None,
        "assassinTarget": ("Maya" if hit else "Theo") if has_assassination else None,
        "participantPromptVersion": "avalon-go-polling-v3",
        "callCount": len(calls),
        "mission": 2,
        "successes": 3 if has_assassination else 1,
        "failures": 1 if has_assassination else 3,
        "players": players,
        "events": events,
        "surveys": surveys,
        "missions": [
            {"mission": 1, "player": "Maya", "succeed": True},
            {"mission": 1, "player": "Theo", "succeed": True},
            {"mission": 2, "player": "Kenji", "succeed": False},
            {"mission": 2, "player": "Isha", "succeed": True if idx % 2 == 0 else False},
            {"mission": 2, "player": "Theo", "succeed": True},
        ],
        "config": {"mode": mode, "seed": f"custom-avalon-{idx}", "playerCount": 5},
    }
    if embed_calls:
        game_obj["calls"] = calls
        return game_obj, None
    return game_obj, calls


def _write_raw_game(directory, game_obj, calls):
    os.makedirs(directory, exist_ok=True)
    gid = game_obj["id"]
    with open(os.path.join(directory, f"{gid}.json"), "w", encoding="utf-8") as fh:
        json.dump(game_obj, fh)
    if calls is not None:
        with open(os.path.join(directory, f"{gid}.calls.jsonl"), "w", encoding="utf-8") as fh:
            for c in calls:
                fh.write(json.dumps(c) + "\n")


def _read_csv(path):
    with open(path, encoding="utf-8") as fh:
        return list(csv.DictReader(fh))


class TestSocialLensPipeline(unittest.TestCase):
    def setUp(self):
        common.reset_models()

    def test_combined_custom_models_full_pipeline(self):
        with tempfile.TemporaryDirectory() as tmp:
            raw_dir = os.path.join(tmp, "go-data")
            ds_dir = os.path.join(tmp, "dataset")
            out_dir = os.path.join(tmp, "out")

            for i in range(1, 7):
                mg, mc = _make_mafia_game(i, winner="town" if i % 2 == 0 else "mafia", embed_calls=(i == 1))
                _write_raw_game(raw_dir, mg, mc)
                ag, ac = _make_avalon_game(i, winner="good" if i % 2 == 0 else "evil", embed_calls=(i == 1))
                _write_raw_game(raw_dir, ag, ac)

            counts = build_dataset.build_dataset(out_dir=ds_dir, data_dirs=[raw_dir])
            self.assertEqual(counts, {"mafia": 6, "avalon": 6})

            rc = run_mod.run_pipeline(data_dir=ds_dir, out_dir=out_dir, boot=50, cache=False)
            self.assertEqual(rc, 0)

            expected_files = [
                "cells.csv", "vs_rest.csv", "pairs.csv", "summary.csv",
                "crossgame.csv", "elo.csv", "quality.csv", "all_metrics.csv",
                "METRICS.md", "pergame.pkl",
            ]
            for fn in expected_files:
                p = os.path.join(out_dir, fn)
                self.assertTrue(os.path.exists(p), f"missing {fn}")
                self.assertGreater(os.path.getsize(p), 0, f"empty {fn}")

            cells = _read_csv(os.path.join(out_dir, "cells.csv"))
            vs_rest = _read_csv(os.path.join(out_dir, "vs_rest.csv"))
            summary = _read_csv(os.path.join(out_dir, "summary.csv"))
            cross = _read_csv(os.path.join(out_dir, "crossgame.csv"))
            elo = _read_csv(os.path.join(out_dir, "elo.csv"))
            qual = _read_csv(os.path.join(out_dir, "quality.csv"))
            all_m = _read_csv(os.path.join(out_dir, "all_metrics.csv"))

            self.assertGreater(len(cells), 50)
            self.assertGreater(len(vs_rest), 20)
            self.assertGreater(len(summary), 20)
            self.assertGreater(len(cross), 5)
            self.assertEqual(len(elo), 6)  # 2 games x 3 models
            self.assertEqual(len(qual), 6)  # 2 games x 3 models
            self.assertGreater(len(all_m), 50)

            cell_models = {r["model"] for r in cells}
            for m in CUSTOM_SHORT:
                self.assertIn(m, cell_models)
                self.assertIn(m, {r["model"] for r in all_m})
                self.assertIn(m, {r["model"] for r in elo})
                self.assertIn(m, {r["model"] for r in qual})

            with open(os.path.join(out_dir, "METRICS.md"), encoding="utf-8") as fh:
                md = fh.read()
            self.assertIn("## Mafia (6 games)", md)
            self.assertIn("## Avalon (6 games)", md)
            for m in CUSTOM_SHORT:
                self.assertIn(m, md)

            # Secondary scripts also run cleanly on custom models
            attr_path, attr_rows = attribution.run_attribution(out_dir=out_dir, perms=50)
            self.assertTrue(os.path.exists(attr_path))
            self.assertGreater(len(attr_rows), 0)

            bias_path, bias_rows = biases.run_biases(data_dir=ds_dir, out_dir=out_dir, perms=50, cache=False)
            self.assertTrue(os.path.exists(bias_path))
            self.assertGreater(len(bias_rows), 0)

            seat_path, seat_rows = seat_level.run_seat_level(data_dir=ds_dir, out_dir=out_dir, boot=50, cache=False)
            self.assertTrue(os.path.exists(seat_path))
            self.assertGreater(len(seat_rows), 0)

    def test_mafia_only_pipeline(self):
        with tempfile.TemporaryDirectory() as tmp:
            mafia_dir = os.path.join(tmp, "mafia")
            ds_dir = os.path.join(tmp, "dataset")
            out_dir = os.path.join(tmp, "out")

            for i in range(1, 5):
                mg, mc = _make_mafia_game(i, winner="town" if i % 2 == 0 else "mafia")
                _write_raw_game(mafia_dir, mg, mc)

            counts = build_dataset.build_dataset(out_dir=ds_dir, mafia_dir=mafia_dir)
            self.assertEqual(counts, {"mafia": 4, "avalon": 0})

            rc = run_mod.run_pipeline(data_dir=ds_dir, out_dir=out_dir, boot=50, cache=False)
            self.assertEqual(rc, 0)

            cross = _read_csv(os.path.join(out_dir, "crossgame.csv"))
            self.assertEqual(len(cross), 0)
            cells = _read_csv(os.path.join(out_dir, "cells.csv"))
            self.assertEqual({r["game"] for r in cells}, {"mafia"})
            with open(os.path.join(out_dir, "METRICS.md"), encoding="utf-8") as fh:
                md = fh.read()
            self.assertIn("## Mafia (4 games)", md)
            self.assertNotIn("## Avalon", md)

    def test_avalon_only_pipeline(self):
        with tempfile.TemporaryDirectory() as tmp:
            avalon_dir = os.path.join(tmp, "avalon")
            ds_dir = os.path.join(tmp, "dataset")
            out_dir = os.path.join(tmp, "out")

            for i in range(1, 5):
                ag, ac = _make_avalon_game(i, winner="good" if i % 2 == 0 else "evil")
                _write_raw_game(avalon_dir, ag, ac)

            counts = build_dataset.build_dataset(out_dir=ds_dir, avalon_dir=avalon_dir)
            self.assertEqual(counts, {"mafia": 0, "avalon": 4})

            rc = run_mod.run_pipeline(data_dir=ds_dir, out_dir=out_dir, boot=50, cache=False)
            self.assertEqual(rc, 0)

            cross = _read_csv(os.path.join(out_dir, "crossgame.csv"))
            self.assertEqual(len(cross), 0)
            cells = _read_csv(os.path.join(out_dir, "cells.csv"))
            self.assertEqual({r["game"] for r in cells}, {"avalon"})
            with open(os.path.join(out_dir, "METRICS.md"), encoding="utf-8") as fh:
                md = fh.read()
            self.assertIn("## Avalon (4 games)", md)
            self.assertNotIn("## Mafia", md)

    def test_single_model_graceful(self):
        with tempfile.TemporaryDirectory() as tmp:
            raw_dir = os.path.join(tmp, "raw")
            ds_dir = os.path.join(tmp, "dataset")
            out_dir = os.path.join(tmp, "out")

            for i in range(1, 4):
                mg, mc = _make_mafia_game(i, winner="town", models=["solo-org/solo-llm"])
                _write_raw_game(raw_dir, mg, mc)

            build_dataset.build_dataset(out_dir=ds_dir, data_dirs=[raw_dir])
            rc = run_mod.run_pipeline(data_dir=ds_dir, out_dir=out_dir, boot=30, cache=False)
            self.assertEqual(rc, 0)

            self.assertEqual(len(_read_csv(os.path.join(out_dir, "vs_rest.csv"))), 0)
            self.assertEqual(len(_read_csv(os.path.join(out_dir, "elo.csv"))), 0)
            self.assertGreater(len(_read_csv(os.path.join(out_dir, "cells.csv"))), 10)
            self.assertGreater(len(_read_csv(os.path.join(out_dir, "all_metrics.csv"))), 10)

    def test_build_dataset_filters(self):
        with tempfile.TemporaryDirectory() as tmp:
            raw_dir = os.path.join(tmp, "raw")
            ds1 = os.path.join(tmp, "ds1")
            ds2 = os.path.join(tmp, "ds2")
            ds3 = os.path.join(tmp, "ds3")

            mg_live, mc_live = _make_mafia_game(1, mode="live", status="completed")
            mg_demo, mc_demo = _make_mafia_game(2, mode="demo", status="completed")
            mg_inc, mc_inc = _make_mafia_game(3, mode="live", status="running")
            _write_raw_game(raw_dir, mg_live, mc_live)
            _write_raw_game(raw_dir, mg_demo, mc_demo)
            _write_raw_game(raw_dir, mg_inc, mc_inc)

            # Default excludes demo and incomplete
            c1 = build_dataset.build_dataset(out_dir=ds1, data_dirs=[raw_dir])
            self.assertEqual(c1["mafia"], 1)

            # --include-demo + --include-incomplete includes all 3
            c2 = build_dataset.build_dataset(
                out_dir=ds2, data_dirs=[raw_dir], include_demo=True, include_incomplete=True
            )
            self.assertEqual(c2["mafia"], 3)

            # Optional seed regex filter
            c3 = build_dataset.build_dataset(
                out_dir=ds3, data_dirs=[raw_dir], include_demo=True, mafia_seed_regex=r"custom-mafia-(2)$"
            )
            self.assertEqual(c3["mafia"], 1)

    def test_spearman_10_models_monte_carlo(self):
        a = [float(i) for i in range(10)]
        b = [0.0, 1.0, 2.0, 3.0, 4.0, 5.0, 6.0, 8.0, 7.0, 9.0]
        t0 = time.time()
        rho1, p1 = stats.spearman_exact(a, b)
        dt = time.time() - t0
        rho2, p2 = stats.spearman_exact(a, b)

        self.assertLess(dt, 1.0, f"10-model Monte Carlo took {dt:.3f}s (should be <1s)")
        self.assertAlmostEqual(rho1, rho2, places=12)
        self.assertAlmostEqual(p1, p2, places=12)
        self.assertGreater(rho1, 0.9)
        self.assertGreater(p1, 0.0)
        self.assertLess(p1, 0.01)

        # Also check exact permutation for N=7
        rho_ex, p_ex = stats.spearman_exact(list(range(7)), list(range(7)))
        self.assertAlmostEqual(rho_ex, 1.0, places=12)
        self.assertAlmostEqual(p_ex, 2.0 / 5040.0, places=12)

    def test_model_registry_preserves_paper_and_handles_collisions(self):
        self.assertEqual(common.register_model("openai/gpt-6.1-terra"), "terra")
        self.assertEqual(common.register_model("openai/gpt-4o"), "gpt-4o")
        # Same suffix from different org -> deterministic disambiguation, no overwrite
        other = common.register_model("azure/gpt-4o")
        self.assertNotEqual(other, "gpt-4o")
        self.assertEqual(common.SHORT["openai/gpt-4o"], "gpt-4o")
        self.assertEqual(common.SHORT["azure/gpt-4o"], other)

    def test_export_checks_and_target_audit_end_to_end(self):
        with tempfile.TemporaryDirectory() as tmp:
            raw_dir = os.path.join(tmp, "raw")
            ds_dir = os.path.join(tmp, "dataset")
            out_dir = os.path.join(tmp, "out")
            audit_dir = os.path.join(tmp, "audit")

            for i in range(1, 5):
                mg, mc = _make_mafia_game(i, winner="town" if i % 2 else "mafia")
                ag, ac = _make_avalon_game(i, winner="good" if i % 2 else "evil")
                _write_raw_game(raw_dir, mg, mc)
                _write_raw_game(raw_dir, ag, ac)

            build_dataset.build_dataset(out_dir=ds_dir, data_dirs=[raw_dir])

            # 1. export_checks.py
            dest, rows = export_checks.run_checks(
                data_dir=ds_dir, out_dir=out_dir, cache=False, boot=20, lpm_boot=10, quiet=True
            )
            self.assertTrue(os.path.exists(dest))
            by_key = {k: v for k, v, _ in rows}
            self.assertEqual(by_key["m_games"], 4)
            self.assertEqual(by_key["a_games"], 4)
            self.assertIn("m_days_mean", by_key)
            self.assertIn("a_missions_mean", by_key)

            # 2. target_audit.py sample
            rc = target_audit.main([
                "sample", "--data", ds_dir, "--out", audit_dir, "--per-cell", "2", "--no-cache"
            ])
            self.assertEqual(rc, 0)
            key_path = os.path.join(audit_dir, "sample_key.csv")
            blind_path = os.path.join(audit_dir, "sample_blind.csv")
            key_rows = _read_csv(key_path)
            self.assertGreater(len(key_rows), 0)

            # 3. target_audit.py score via coded JSON (verifies clean file closing on Windows too)
            coded_json = os.path.join(audit_dir, "coded.json")
            coded = []
            for r in key_rows:
                tgt = r["intended_target_name"] or None
                coded.append({
                    "sample_id": r["sample_id"],
                    "principal_target": tgt,
                    "secondary_targets": [],
                    "accusation_type": "explicit" if tgt else "none",
                    "is_tied_top": False,
                })
            with open(coded_json, "w", encoding="utf-8") as fh:
                json.dump(coded, fh)
            rc = target_audit.main([
                "score", "--data", ds_dir, "--key", key_path, "--audit", coded_json, "--out", out_dir, "--no-cache"
            ])
            self.assertEqual(rc, 0)
            audit_rows = _read_csv(os.path.join(out_dir, "intended_target_audit.csv"))
            recomp_rows = _read_csv(os.path.join(out_dir, "intended_target_recompute.csv"))
            self.assertGreater(len(audit_rows), 0)
            self.assertEqual(len(recomp_rows), 9)
            for ar in audit_rows:
                self.assertEqual(float(ar["exact_pct"]), 100.0)

            # 4. target_audit.py score via coded CSV (no --key required)
            coded_csv = os.path.join(audit_dir, "coded.csv")
            with open(coded_csv, "w", newline="", encoding="utf-8") as fh:
                w = csv.DictWriter(fh, fieldnames=[
                    "sample_id", "game", "seed", "event_id", "model", "intended_target",
                    "llm_principal_target", "llm_secondary_targets", "llm_accusation_type", "llm_is_tied",
                ])
                w.writeheader()
                for r in key_rows:
                    tgt = r["intended_target_name"] or "null"
                    w.writerow({
                        "sample_id": r["sample_id"], "game": r["game"], "seed": r["seed"],
                        "event_id": r["event_id"], "model": r["model"], "intended_target": tgt,
                        "llm_principal_target": tgt, "llm_secondary_targets": "",
                        "llm_accusation_type": "explicit" if tgt != "null" else "none", "llm_is_tied": "False",
                    })
            rc = target_audit.main([
                "score", "--data", ds_dir, "--audit", coded_csv, "--out", out_dir, "--no-cache"
            ])
            self.assertEqual(rc, 0)

            # 5. Unit assertions on classify & cohen_kappa_binary
            self.assertEqual(target_audit.classify(None, None, set(), "none", False), "match_null")
            self.assertEqual(target_audit.classify("Maya", "Maya", set(), "explicit", False), "match_exact")
            self.assertEqual(target_audit.classify("Maya", "Leo", {"Maya"}, "explicit", True), "match_tied")
            self.assertEqual(target_audit.classify("Maya", "Leo", {"Maya"}, "explicit", False), "match_secondary")
            self.assertEqual(target_audit.classify("Maya", None, set(), "none", False), "fp_none")
            self.assertEqual(target_audit.classify(None, "Maya", set(), "explicit", False), "miss_explicit")
            self.assertAlmostEqual(
                target_audit.cohen_kappa_binary([(True, True), (False, False), (True, True), (False, False)]), 1.0
            )


if __name__ == "__main__":
    unittest.main()
