"""Read-only planner load test inside the preview app. Does not create jobs."""
import argparse
import concurrent.futures
import json
import statistics
import time
import urllib.request

import yaml

PARTS = [
    ("/var/log", "디렉터리", "directory"),
    ("/etc/hosts", "파일", "file"),
    ("/usr/bin", "디렉터리", "directory"),
]


def probe(i):
    offset = i % len(PARTS)
    items = PARTS[offset:] + PARTS[:offset]
    paths = ", ".join(f"{p} {label}" for p, label, _ in items)
    data = dict(title="경로 종류 일괄 확인", inventory="lab", group="kiki_go_test",
                request=f"kiki.formtest.path_info 모듈로 {paths} 순서대로 경로 종류를 조회해 줘.")
    start = time.monotonic()
    try:
        with urllib.request.urlopen("http://127.0.0.1:8000/api/jobs/builder/plan",
                                    json.dumps(data).encode(), timeout=150) as res:
            plan = json.load(res)
        play, = yaml.safe_load(plan["yaml"])
        task, = play["tasks"]
        rows = [dict(path=p, name=p.split("/")[-1], kind=k) for p, _, k in items]
        if (play["hosts"] != data["group"] or play["gather_facts"] is not False
                or set(play) - {"hosts", "name", "gather_facts", "tasks"}
                or set(task) - {"name", "kiki.formtest.path_info", "no_log"}
                or task["kiki.formtest.path_info"] != {"paths": rows}
                or "{{" in plan["yaml"] or "{%" in plan["yaml"]):
            raise ValueError("unexpected play")
        result = "ok:" + str(plan.get("repair_attempts"))
    except Exception as exc:
        result = type(exc).__name__ + str(getattr(exc, "code", ""))
    return i, result, round(time.monotonic() - start, 2)


def main(seconds):
    start = time.monotonic()
    results = []
    with concurrent.futures.ThreadPoolExecutor(2) as pool:
        while time.monotonic() - start < seconds:
            for row in pool.map(probe, range(len(results), len(results) + 2)):
                results.append(row)
                print(round(time.monotonic() - start), *row, flush=True)
            if time.monotonic() - start < seconds:
                time.sleep(6)
    ok = sum(r[1].startswith("ok") for r in results)
    times = [r[2] for r in results]
    print("total", len(results), "ok", ok, "median", statistics.median(times), "max", max(times))
    return int(ok != len(results))


if __name__ == "__main__":
    parser = argparse.ArgumentParser()
    parser.add_argument("--seconds", type=int, default=620)
    args = parser.parse_args()
    if not 1 <= args.seconds <= 86400:
        parser.error("seconds must be 1..86400")
    raise SystemExit(main(args.seconds))
