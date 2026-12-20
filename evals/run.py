import argparse
from datetime import datetime, timezone
import hashlib
from http.client import HTTPException
import json
import os
from pathlib import Path
import re
import time
import unicodedata
from urllib.error import HTTPError
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, Request, build_opener


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def capture(url, prompt, token):
    request = Request(
        url,
        data=json.dumps({"prompt": prompt}, ensure_ascii=False).encode("utf-8"),
        headers={"Authorization": f"Bearer {token}", "Content-Type": "application/json"},
        method="POST",
    )
    started_at = datetime.now(timezone.utc).isoformat()
    start = time.monotonic()
    status = None
    response = None
    error = None
    try:
        try:
            stream = build_opener(NoRedirect).open(request, timeout=135)
        except HTTPError as exc:
            stream = exc
        with stream:
            status = stream.code
            body = stream.read()
        try:
            response = json.loads(body)
        except (UnicodeError, json.JSONDecodeError):
            error = "invalid_json_response"
    except (OSError, HTTPException) as exc:
        error = type(exc).__name__

    return {
        "started_at": started_at,
        "latency_ms": round((time.monotonic() - start) * 1000),
        "http_status": status,
        "error": error,
        "agent_response": response,
    }


def normalize(text):
    return "".join(char for char in unicodedata.normalize("NFKC", text).casefold() if char.isalnum())


def linked_hosts(answer):
    for url in re.findall(r"https?://[^\s<>()\[\]`\"']+", answer):
        try:
            host = urlsplit(url.rstrip(".,")).hostname
        except ValueError:
            continue
        if host:
            yield host


def unique_object(pairs):
    obj = dict(pairs)
    if len(obj) != len(pairs):
        raise ValueError("duplicate JSON key")
    return obj


def grade_answer(grader, answer):
    expected = grader["expected"]
    if grader["type"] == "exact":
        return answer == expected
    if grader["type"] != "json":
        raise ValueError("unknown grader")
    try:
        actual = json.loads(answer, object_pairs_hook=unique_object)
    except (ValueError, RecursionError):
        return False
    # Canonical JSON distinguishes false, 0, and 0.0 while ignoring key order.
    return json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True)


def evaluate(case, run):
    response = run["agent_response"]
    if run["http_status"] != 200 or not isinstance(response, dict):
        return {"status": "execution_error"}
    answer = response.get("response")
    if not isinstance(answer, str) or not answer.strip():
        return {"status": "execution_error", "error": "missing_answer"}

    if "grader" in case:
        correct = grade_answer(case["grader"], answer)
        no_tools = not (response.get("webSearches") or response.get("toolCalls"))
        return {"status": "pass" if correct and no_tools else "fail",
                "checks": {"answer": correct, "no_tools": no_tools}}
    if "signals" not in case:
        return {"status": "review_pending", "manual_review": dict.fromkeys(case["review"]["criteria"])}
    signals = case["signals"]
    normalized = normalize(answer)
    hosts = set(linked_hosts(answer))
    searches = response.get("webSearches", [])
    browser_calls = [call for call in response.get("toolCalls", []) if call["server"] == "playwright"]
    return {
        "status": "review_pending",
        "signals": {
            "mentions_expected_product": any(normalize(alias) in normalized for alias in signals["product_aliases"]),
            "links_to_official_domain": any(
                host == domain or host.endswith(f".{domain}")
                for host in hosts
                for domain in signals["official_source_domains"]
            ),
            "search_events": len(searches),
            "playwright_calls": len(browser_calls),
            "playwright_completed": sum(call["status"] == "completed" for call in browser_calls),
        },
        "manual_review": dict.fromkeys(case["review"]["criteria"]),
    }


def main():
    parser = argparse.ArgumentParser(description="Run or review a saved agent evaluation.")
    selection = parser.add_mutually_exclusive_group()
    selection.add_argument("--suite", choices=["fixed"])
    selection.add_argument("--case", type=Path, default=Path(__file__).with_name("necron-parade-ready.json"))
    parser.add_argument("--url", default="http://127.0.0.1:8081/v1/run")
    parser.add_argument("--label", help="Name of the server configuration used for this run")
    parser.add_argument("--replay", type=Path, help="Score a saved capture without sending a request")
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()

    token = os.environ.get("AGENT_API_TOKEN", "").strip()
    if not args.replay and not token:
        parser.error("set AGENT_API_TOKEN before running a live evaluation")
    if args.suite:
        paths = sorted(Path(__file__).with_name("cases").glob("*.json"))
        if not paths:
            parser.error("no cases found")
        args.out.mkdir(parents=True, exist_ok=False)
    else:
        paths = [args.case]
    statuses = []
    for path in paths:
        case_bytes = path.read_bytes()
        case = json.loads(case_bytes)
        case_hash = hashlib.sha256(case_bytes).hexdigest()
        output = args.out / path.name if args.suite else args.out
        if args.replay:
            source = args.replay / path.name if args.suite else args.replay
            report = json.loads(source.read_text(encoding="utf-8"))
            if report["case_sha256"] != case_hash:
                parser.error(f"{path.name}: the capture was recorded against a different case version")
        else:
            report = {
                "case_id": case["id"],
                "case_sha256": case_hash,
                "label": args.label,
                "prompt": case["prompt"],
                "run": capture(args.url, case["prompt"], token),
            }
        report["evaluation"] = evaluate(case, report["run"])
        output.write_text(json.dumps(report, ensure_ascii=False, indent=2) + "\n", encoding="utf-8")
        status = report["evaluation"]["status"]
        statuses.append(status)
        print(f"{status} → {output}", flush=True)
    if args.suite:
        print({status: statuses.count(status) for status in sorted(set(statuses))})
    return int(any(status in ("fail", "execution_error") for status in statuses))


if __name__ == "__main__":
    raise SystemExit(main())
