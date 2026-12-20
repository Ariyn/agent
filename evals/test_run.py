import contextlib
import io
import json
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

import run


class FixedSuite(unittest.TestCase):
    def test_strict_json(self):
        grader = {"type": "json", "expected": {"n": 0, "ids": [1, 2]}}
        self.assertTrue(run.grade_answer(grader, '{"ids":[1,2], "n":0}'))
        for answer in ('{"n":false,"ids":[1,2]}', '{"n":0,"ids":[2,1]}',
                       '{"n":1,"n":0,"ids":[1,2]}', 'invalid', '{"n":0.0,"ids":[1,2]}'):
            self.assertFalse(run.grade_answer(grader, answer))

    def test_tool_and_transport_failures(self):
        case = {"grader": {"type": "exact", "expected": "OK"}}
        response = {"response": "OK", "toolCalls": [{"server": "test"}]}
        result = {"http_status": 200, "agent_response": response}
        self.assertEqual(run.evaluate(case, result)["status"], "fail")
        result["http_status"] = 503
        self.assertEqual(run.evaluate(case, result)["status"], "execution_error")

    def test_suite_and_replay(self):
        cases = {}
        for path in Path(__file__).with_name("cases").glob("*.json"):
            case = json.loads(path.read_text())
            self.assertEqual(case["id"], path.stem)
            self.assertNotIn(case["prompt"], cases)
            cases[case["prompt"]] = case

        def respond(req, timeout):
            body = json.loads(req.data)
            self.assertEqual(list(body), ["prompt"])
            case = cases[body["prompt"]]
            grader = case.get("grader", {})
            value = grader.get("expected", "manual")
            answer = json.dumps(value) if grader.get("type") == "json" else value
            result = io.BytesIO(json.dumps({"response": answer}).encode())
            result.code = 200
            return result

        with tempfile.TemporaryDirectory() as folder, patch.object(run, "build_opener") as opener, \
                patch.dict(run.os.environ, AGENT_API_TOKEN="fixture"), contextlib.redirect_stdout(io.StringIO()):
            opener.return_value.open.side_effect = respond
            first, replay = Path(folder) / "first", Path(folder) / "second"
            for target, extra in [(first, []), (replay, ["--replay", str(first)])]:
                with patch("sys.argv", ["run", "--suite", "fixed", "--out", str(target), *extra]):
                    self.assertEqual(run.main(), 0)
                statuses = [json.loads(p.read_text())["evaluation"]["status"] for p in target.glob("*.json")]
                self.assertEqual((statuses.count("pass"), statuses.count("review_pending")), (11, 4))
            self.assertEqual(opener.return_value.open.call_count, len(cases))
            for path in first.glob("*.json"):
                self.assertEqual(path.read_bytes(), (replay / path.name).read_bytes())
            path = first / "I01.json"
            report = json.loads(path.read_text())
            report["case_sha256"] = "changed"
            path.write_text(json.dumps(report))
            with patch("sys.argv", ["run", "--suite", "fixed", "--replay", str(first),
                                    "--out", str(Path(folder) / "third")]), \
                    contextlib.redirect_stderr(io.StringIO()), self.assertRaises(SystemExit):
                run.main()
