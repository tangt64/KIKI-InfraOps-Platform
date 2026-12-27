"""Read-only authenticated controller endurance test on loopback."""
import concurrent.futures
import json
from pathlib import Path
import sys
import time
import urllib.request as http

base = "http://127.0.0.1:" + str(int(sys.argv[1]))
minutes = int(sys.argv[2])
assert 1 <= minutes <= 1440
job = Path("job.id").read_text().strip()
paths = ["/health/ready", "/api/jobs", "/api/jobs/" + job, "/api/jobs/" + job + "/execution/run/metadata"]
payload = json.dumps(dict(username="opsadmin", password=Path("qa.secret").read_text().strip())).encode()
with http.urlopen(http.Request(base + "/api/v1/login", payload, {"Content-Type": "application/json"}), timeout=8) as r:
    token = json.load(r)["access_token"]


def probe(path):
    start = time.monotonic()
    try:
        req = http.Request(base + path, headers={"X-KIKI-USER-TOKEN": token})
        with http.urlopen(req, timeout=6) as res:
            data = json.load(res)
        if path == paths[0]:
            ok = data["database"] == "ok"
        elif path == paths[1]:
            ok = any(x["job_id"] == job for x in data)
        elif path == paths[2]:
            ok = data["status"] == "SUCCESS"
        else:
            ok = data["return_code"] == 0
        return ok, time.monotonic() - start
    except Exception:
        return False, time.monotonic() - start


started = time.monotonic()
samples, failures, report = [], 0, 0
print(time.strftime("%FT%TZ", time.gmtime()), "start", minutes, flush=True)
with concurrent.futures.ThreadPoolExecutor(max_workers=4) as pool:
    while time.monotonic() - started < minutes * 60:
        tick = time.monotonic()
        for ok, elapsed in pool.map(probe, paths):
            samples.append(round(1000 * elapsed, 2))
            failures += int(not ok)
        if tick - started >= report:
            print(int(tick-started), len(samples), failures, max(samples), flush=True)
            report += 60
        time.sleep(max(0, 1 - (time.monotonic()-tick)))
print("done", round(time.monotonic()-started), len(samples), failures, "p95_ms", sorted(samples)[int(.95*len(samples))], "max_ms", max(samples), flush=True)
sys.exit(int(failures > 0))
