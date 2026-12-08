"""
Determinism test for the summarization service.

Sends the same input N times and compares summaries, output token counts,
and word counts across runs to verify that temperature=0 + seed produces
identical results.

Supports both text (JSON) and file (PDF/TXT) inputs, and both the sync
endpoint (/v1/summarize) and the async jobs endpoint (/v1/summarize/jobs).

Usage:
    python test_script.py                                   # defaults
    python test_script.py --runs 10 --base-url http://host:6000
    python test_script.py --file report.pdf --mode async --level detailed
    python test_script.py --text "Your custom text here..."
"""

import argparse
import difflib
import json
import os
import sys
import time
from pathlib import Path
from urllib.request import Request, urlopen
from urllib.error import HTTPError, URLError
from urllib.parse import urlencode

SAMPLE_TEXT = (
    "Artificial intelligence (AI) has undergone a remarkable transformation over the past decade, "
    "driven primarily by advances in deep learning and the availability of large-scale datasets. "
    "In 2023, the global AI market was valued at approximately $196 billion, with projections "
    "suggesting it will reach $1.81 trillion by 2030, representing a compound annual growth rate "
    "of 36.8%. Key sectors benefiting from AI adoption include healthcare, where AI-assisted "
    "diagnostics have demonstrated a 94.5% accuracy rate in detecting certain cancers from medical "
    "imaging; finance, where algorithmic trading now accounts for roughly 60-73% of all equity "
    "trading in the United States; and transportation, where autonomous vehicle technology has "
    "logged over 20 million miles of real-world testing. Large language models (LLMs) such as "
    "GPT-4, Claude, and Gemini have introduced new capabilities in natural language understanding "
    "and generation, achieving near-human performance on standardized benchmarks including the "
    "MMLU (Massive Multitask Language Understanding) test with scores exceeding 86%. However, "
    "these advances raise significant ethical concerns: a 2023 survey of 2,778 AI researchers "
    "found that 36% believe AI could cause a catastrophe at least as severe as a nuclear war, "
    "while 68% expressed concern about AI-generated misinformation affecting democratic processes. "
    "Regulatory frameworks are evolving in response, with the European Union's AI Act establishing "
    "the world's first comprehensive legal framework for AI governance, categorizing AI systems by "
    "risk level and imposing strict requirements on high-risk applications. Meanwhile, investment "
    "in AI safety research has grown from $50 million in 2019 to over $300 million in 2023, "
    "reflecting growing recognition of the need to develop AI systems that are not only capable "
    "but also aligned with human values and societal well-being."
)


def parse_args():
    """Parse command-line arguments."""
    p = argparse.ArgumentParser(description="Summarization determinism tester")
    p.add_argument("--base-url", default=os.getenv("SUMMARIZE_URL", "http://localhost:6000"),
                    help="Base URL of the summarize service (default: $SUMMARIZE_URL or http://localhost:6000)")
    p.add_argument("--runs", type=int, default=5, help="Number of repeated runs (default: 5)")
    p.add_argument("--text", default=None, help="Custom text to summarize (default: built-in sample)")
    p.add_argument("--file", default=None, help="Path to a .txt or .pdf file to summarize")
    p.add_argument("--level", default=None, choices=["brief", "standard", "detailed"],
                    help="Summarization level (default: none / automatic)")
    p.add_argument("--length", type=int, default=None, help="Target summary length in words")
    p.add_argument("--mode", default="sync", choices=["sync", "async"],
                    help="sync = /v1/summarize, async = /v1/summarize/jobs (default: sync)")
    p.add_argument("--poll-interval", type=float, default=2.0,
                    help="Seconds between polls for async jobs (default: 2.0)")
    p.add_argument("--poll-timeout", type=float, default=300.0,
                    help="Max seconds to wait for an async job (default: 300)")
    p.add_argument("--output", default=None, help="Write detailed JSON report to this file")
    return p.parse_args()


def http_request(url, method="GET", data=None, headers=None, content_type=None, timeout=120):
    """Simple HTTP helper using only stdlib."""
    headers = dict(headers or {})
    body = None

    if data is not None:
        if content_type == "application/json":
            body = json.dumps(data).encode()
            headers["Content-Type"] = "application/json"
        else:
            body = data if isinstance(data, bytes) else data.encode()

    req = Request(url, data=body, headers=headers, method=method)
    resp = urlopen(req, timeout=timeout)
    raw = resp.read()
    return resp.status, json.loads(raw) if raw else {}


def build_multipart(fields, files):
    """Build a multipart/form-data body from fields dict and files list of (name, filename, content_bytes)."""
    import uuid as _uuid
    boundary = _uuid.uuid4().hex
    lines = []
    for key, val in fields.items():
        lines.append(f"--{boundary}".encode())
        lines.append(f'Content-Disposition: form-data; name="{key}"'.encode())
        lines.append(b"")
        lines.append(val.encode() if isinstance(val, str) else val)
    for name, filename, content in files:
        lines.append(f"--{boundary}".encode())
        lines.append(f'Content-Disposition: form-data; name="{name}"; filename="{filename}"'.encode())
        lines.append(b"Content-Type: application/octet-stream")
        lines.append(b"")
        lines.append(content)
    lines.append(f"--{boundary}--".encode())
    lines.append(b"")
    body = b"\r\n".join(lines)
    content_type = f"multipart/form-data; boundary={boundary}"
    return body, content_type


def summarize_sync(base_url, text=None, file_path=None, level=None, length=None):
    """Call the sync /v1/summarize endpoint and return the parsed response."""
    params = {}
    if level:
        params["level"] = level
    if length:
        params["length"] = str(length)
    qs = f"?{urlencode(params)}" if params else ""
    url = f"{base_url}/v1/summarize{qs}"

    if file_path:
        fpath = Path(file_path)
        file_bytes = fpath.read_bytes()
        body, ct = build_multipart({}, [("file", fpath.name, file_bytes)])
        req = Request(url, data=body, headers={"Content-Type": ct}, method="POST")
        resp = urlopen(req, timeout=120)
        return json.loads(resp.read())
    else:
        payload = {"text": text or SAMPLE_TEXT}
        _, resp_json = http_request(url, method="POST", data=payload, content_type="application/json")
        return resp_json


def summarize_async(base_url, file_path, level=None, poll_interval=2.0, poll_timeout=300.0):
    """Submit an async job, poll until done, and return the result."""
    fpath = Path(file_path)
    file_bytes = fpath.read_bytes()
    fields = {}
    if level:
        fields["level"] = level
    body, ct = build_multipart(fields, [("file", fpath.name, file_bytes)])

    url = f"{base_url}/v1/summarize/jobs"
    req = Request(url, data=body, headers={"Content-Type": ct}, method="POST")
    resp = urlopen(req, timeout=60)
    job = json.loads(resp.read())
    job_id = job["job_id"]
    print(f"    job created: {job_id}")

    deadline = time.time() + poll_timeout
    while time.time() < deadline:
        time.sleep(poll_interval)
        status_code, detail = http_request(f"{base_url}/v1/summarize/jobs/{job_id}/result")
        if status_code == 200:
            return detail
        if status_code != 202:
            raise RuntimeError(f"Unexpected status {status_code} polling job {job_id}: {detail}")
    raise TimeoutError(f"Job {job_id} did not complete within {poll_timeout}s")


def run_one(args, run_idx):
    """Execute a single summarization run and return the response dict + elapsed time."""
    t0 = time.time()
    if args.mode == "async":
        if not args.file:
            raise ValueError("--file is required for async mode")
        resp = summarize_async(args.base_url, args.file, args.level,
                               args.poll_interval, args.poll_timeout)
    else:
        resp = summarize_sync(args.base_url, args.text, args.file, args.level, args.length)
    elapsed = time.time() - t0
    return resp, elapsed


def compare_results(results):
    """Compare all runs against the first. Returns (is_deterministic, report_dict)."""
    baseline = results[0]
    b_summary = baseline["resp"]["data"]["summary"]
    b_output_tokens = baseline["resp"]["usage"]["output_tokens"]
    b_summary_length = baseline["resp"]["data"]["summary_length"]

    mismatches = []
    token_counts = [b_output_tokens]
    word_counts = [b_summary_length]
    summaries = [b_summary]

    for r in results[1:]:
        summary = r["resp"]["data"]["summary"]
        output_tokens = r["resp"]["usage"]["output_tokens"]
        summary_length = r["resp"]["data"]["summary_length"]

        token_counts.append(output_tokens)
        word_counts.append(summary_length)
        summaries.append(summary)

        diffs = {}
        if summary != b_summary:
            diff = list(difflib.unified_diff(
                b_summary.splitlines(keepends=True),
                summary.splitlines(keepends=True),
                fromfile=f"run_1",
                tofile=f"run_{r['run']}",
                lineterm="",
            ))
            diffs["summary_diff"] = "\n".join(diff)
        if output_tokens != b_output_tokens:
            diffs["output_tokens"] = {"baseline": b_output_tokens, "this_run": output_tokens}
        if summary_length != b_summary_length:
            diffs["summary_length"] = {"baseline": b_summary_length, "this_run": summary_length}
        if diffs:
            diffs["run"] = r["run"]
            mismatches.append(diffs)

    is_deterministic = len(mismatches) == 0

    report = {
        "total_runs": len(results),
        "deterministic": is_deterministic,
        "output_token_counts": token_counts,
        "summary_word_counts": word_counts,
        "processing_times_ms": [r["resp"].get("meta", {}).get("processing_time_ms") or r.get("elapsed_ms") for r in results],
        "model": results[0]["resp"].get("meta", {}).get("model", "unknown"),
    }
    if mismatches:
        report["mismatches"] = mismatches

    return is_deterministic, report, summaries


def main():
    """Run the summarization determinism test."""
    args = parse_args()

    print(f"Summarization Determinism Test")
    print(f"{'=' * 50}")
    print(f"  Endpoint:  {args.base_url}")
    print(f"  Mode:      {args.mode}")
    print(f"  Runs:      {args.runs}")
    print(f"  Level:     {args.level or '(automatic)'}")
    print(f"  Length:    {args.length or '(automatic)'}")
    print(f"  Input:     {'file: ' + args.file if args.file else 'text (' + str(len(args.text or SAMPLE_TEXT)) + ' chars)'}")
    print()

    # Health check
    try:
        status, body = http_request(f"{args.base_url}/health")
        if body.get("status") != "ok":
            print(f"WARNING: health check returned {body}")
    except Exception as e:
        print(f"ERROR: Cannot reach service at {args.base_url}/health: {e}")
        sys.exit(1)
    print("Health check passed.\n")

    results = []
    for i in range(1, args.runs + 1):
        print(f"  Run {i}/{args.runs} ...", end=" ", flush=True)
        try:
            resp, elapsed = run_one(args, i)
            elapsed_ms = int(elapsed * 1000)
            out_tokens = resp.get("usage", {}).get("output_tokens", "?")
            word_count = resp.get("data", {}).get("summary_length", "?")
            print(f"done  (output_tokens={out_tokens}, words={word_count}, time={elapsed_ms}ms)")
            print(resp)
            results.append({"run": i, "resp": resp, "elapsed_ms": elapsed_ms})
        except Exception as e:
            print(f"FAILED: {e}")
            sys.exit(1)

    print()
    is_det, report, summaries = compare_results(results)

    print(f"{'=' * 50}")
    print(f"Results")
    print(f"{'=' * 50}")
    print(f"  Model:             {report['model']}")
    print(f"  Output tokens:     {report['output_token_counts']}")
    print(f"  Summary words:     {report['summary_word_counts']}")
    print(f"  Processing times:  {report['processing_times_ms']}")
    print()

    if is_det:
        print("PASS: All runs produced identical output.")
    else:
        print(f"FAIL: {len(report['mismatches'])} run(s) differ from baseline.")
        print()
        for m in report["mismatches"]:
            print(f"  --- Run {m['run']} ---")
            if "output_tokens" in m:
                print(f"    output_tokens: {m['output_tokens']['baseline']} -> {m['output_tokens']['this_run']}")
            if "summary_length" in m:
                print(f"    summary_words: {m['summary_length']['baseline']} -> {m['summary_length']['this_run']}")
            if "summary_diff" in m:
                print(f"    summary diff:")
                for line in m["summary_diff"].splitlines():
                    print(f"      {line}")
            print()

    if args.output:
        report["summaries"] = summaries
        Path(args.output).write_text(json.dumps(report, indent=2))
        print(f"Detailed report written to {args.output}")

    sys.exit(0 if is_det else 1)


if __name__ == "__main__":
    main()
