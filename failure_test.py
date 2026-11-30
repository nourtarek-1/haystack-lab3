#!/usr/bin/env python3
"""Failure tests for the Haystack photo store (Lab 3, section 6).

Runs the three required failures while a background reader keeps reading
photos through the front end, with no retries, so every error is counted:

  store-kill  A store is killed and restarted. Reads continue from the other
              replica; the restarted store rebuilds its index from its volume
              file (checked by reading every photo straight from that store).
  cache-kill  The photo cache is killed. Reads fall through to the stores with
              no errors; the cache is used again once it is back.
  partition   The network between the front end and one store is cut. Reads
              continue; once it heals, the store is reachable again and new
              uploads reach it.

Python 3.9+, standard library only. Needs the docker CLI and the system
running (docker compose up -d --build --wait). Defaults come from haystack.env.

  python3 failure_test.py                       # all three
  python3 failure_test.py --only cache-kill     # one of them
  python3 failure_test.py --json failures.json  # also write results as JSON
"""

import argparse
import hashlib
import json
import os
import struct
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
import zlib

SCENARIOS = ("store-kill", "cache-kill", "partition")


# ---------------------------------------------------------------------------
# Helpers
# ---------------------------------------------------------------------------

def load_env(path):
    """Read KEY=VALUE lines from haystack.env (missing file -> empty)."""
    env = {}
    try:
        with open(path) as f:
            for line in f:
                line = line.strip()
                if line and not line.startswith("#") and "=" in line:
                    k, v = line.split("=", 1)
                    env[k.strip()] = v.strip()
    except OSError:
        pass
    return env


def make_png(seed, w=96, h=96):
    """A small, unique RGB PNG."""
    rows = b"".join(
        b"\x00" + bytes(v for x in range(w)
                        for v in ((x * 7 + y + seed) % 256, (y * 3 + seed) % 256, (x ^ y ^ seed) % 256))
        for y in range(h))

    def chunk(tag, data):
        return struct.pack(">I", len(data)) + tag + data + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF)

    return (b"\x89PNG\r\n\x1a\n"
            + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows))
            + chunk(b"IEND", b""))


def http(method, url, body=None, headers=None, timeout=10):
    """Return (status, body). Network errors return status 0."""
    req = urllib.request.Request(url, data=body, method=method, headers=headers or {})
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, e.read()
    except Exception as e:  # refused, reset, timeout
        return 0, str(e).encode()


def sha(b):
    return hashlib.sha256(b).hexdigest()


def docker(*args, check=True):
    p = subprocess.run(["docker", *args], capture_output=True, timeout=120)
    if check and p.returncode != 0:
        raise RuntimeError(f"docker {' '.join(args)} failed: {p.stderr.decode(errors='replace').strip()[:200]}")
    return p


def percentile(values, p):
    if not values:
        return None
    s = sorted(values)
    return s[min(len(s) - 1, int(round(p / 100 * (len(s) - 1))))]


def log(msg):
    print(f"  {time.strftime('%H:%M:%S')}  {msg}", flush=True)


# ---------------------------------------------------------------------------
# Test context
# ---------------------------------------------------------------------------

class Ctx:
    def __init__(self, a):
        self.base = a.base.rstrip("/")
        self.stores = a.stores
        self.cache = a.cache
        self.network = a.network
        self.frontend = a.frontend
        self.photos = {}      # id -> {"full": sha, "thumb": sha}
        self.deleted_id = None

    # -- front end --------------------------------------------------------

    def upload(self, seed):
        s, body = http("POST", f"{self.base}/photos", make_png(seed), {"Content-Type": "image/png"}, timeout=30)
        if s != 201:
            return None, s
        return json.loads(body)["id"], s

    def read(self, pid, size="full"):
        return http("GET", f"{self.base}/photos/{pid}?size={size}")

    def cache_hits(self):
        _, body = http("GET", f"{self.base}/metrics")
        for line in body.decode(errors="replace").splitlines():
            if line.startswith("haystack_cache_hits_total "):
                return float(line.split()[1])
        return 0.0

    # -- a store, read directly from inside the docker network -------------

    def store_get(self, store, pid, size="full"):
        """Read a needle straight from one store, bypassing the front end and cache.
        Returns (status, body); status is 200, 404 or 0 (unreachable)."""
        p = docker("exec", self.frontend, "wget", "-qO-",
                   f"http://{store}:8080/needles/{pid}?size={size}", check=False)
        if p.returncode == 0:
            return 200, p.stdout
        return (404 if b"404" in p.stderr else 0), b""

    def store_reachable(self, store):
        return docker("exec", self.frontend, "wget", "-qO-", "-T", "2",
                      f"http://{store}:8080/healthz", check=False).returncode == 0

    # -- waiting ----------------------------------------------------------

    def wait_container_healthy(self, name, timeout=60):
        end = time.time() + timeout
        while time.time() < end:
            p = docker("inspect", "-f", "{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}",
                       name, check=False)
            state = p.stdout.decode().split()
            if state[:1] == ["running"] and (len(state) == 1 or state[1] == "healthy"):
                return True
            time.sleep(0.5)
        return False

    def wait_until(self, fn, timeout=60):
        end = time.time() + timeout
        while time.time() < end:
            if fn():
                return True
            time.sleep(0.5)
        return False


class Reader(threading.Thread):
    """Reads every test photo through the front end in a loop, one request at a
    time and with no retries, and records each result under the current phase."""

    def __init__(self, ctx):
        super().__init__(daemon=True)
        self.ctx = ctx
        self.phase = "before"
        self.results = {}  # phase -> list of (ok, latency_s, status)
        self.stop_flag = threading.Event()

    def run(self):
        targets = [(pid, size) for pid in self.ctx.photos for size in ("full", "thumb")]
        i = 0
        while not self.stop_flag.is_set():
            pid, size = targets[i % len(targets)]
            i += 1
            phase = self.phase
            t0 = time.monotonic()
            status, body = self.ctx.read(pid, size)
            dt = time.monotonic() - t0
            ok = status == 200 and sha(body) == self.ctx.photos[pid][size]
            self.results.setdefault(phase, []).append((ok, dt, status))
            time.sleep(0.02)

    def stats(self, phase):
        rows = self.results.get(phase, [])
        lat = [dt * 1000 for _, dt, _ in rows]
        errors = [st for ok, _, st in rows if not ok]
        return {
            "reads": len(rows),
            "errors": len(errors),
            "error_statuses": sorted(set(errors)),
            "p50_ms": round(percentile(lat, 50), 1) if lat else None,
            "p99_ms": round(percentile(lat, 99), 1) if lat else None,
            "max_ms": round(max(lat), 1) if lat else None,
        }


def run_phases(ctx, fault, heal, fault_seconds, wait_recovered):
    """Read before, during and after a fault. Returns the reader's per-phase stats."""
    reader = Reader(ctx)
    reader.start()
    try:
        time.sleep(3)
        reader.phase = "during"
        fault()
        time.sleep(fault_seconds)
    finally:
        reader.phase = "healing"
        heal()
    recovered = wait_recovered()
    reader.phase = "after"
    time.sleep(3)
    reader.stop_flag.set()
    reader.join(timeout=15)
    return {p: reader.stats(p) for p in ("before", "during", "healing", "after")}, recovered


def print_phases(phases):
    log(f"{'phase':<8} {'reads':>6} {'errors':>7} {'p50 ms':>8} {'p99 ms':>8} {'max ms':>8}")
    for name, s in phases.items():
        if s["reads"]:
            log(f"{name:<8} {s['reads']:>6} {s['errors']:>7} {s['p50_ms']:>8} {s['p99_ms']:>8} {s['max_ms']:>8}"
                + (f"   statuses {s['error_statuses']}" if s["errors"] else ""))


def no_read_errors(phases, checks):
    for name, s in phases.items():
        checks.append((f"no read errors {name}", s["errors"] == 0,
                       f"{s['errors']} of {s['reads']} failed, statuses {s['error_statuses']}"))


# ---------------------------------------------------------------------------
# Scenarios
# ---------------------------------------------------------------------------

def store_kill(ctx):
    victim = ctx.stores[0]
    checks = []
    phases, recovered = run_phases(
        ctx,
        fault=lambda: (log(f"docker kill {victim}"), docker("kill", victim)),
        heal=lambda: (log(f"docker start {victim}"), docker("start", victim)),
        fault_seconds=5,
        wait_recovered=lambda: ctx.wait_container_healthy(victim),
    )
    print_phases(phases)
    no_read_errors(phases, checks)
    checks.append(("restarted store is healthy", recovered, f"{victim} not healthy within 60 s"))

    # The restarted store must have rebuilt its index from the volume file:
    # every photo is readable straight from it, and the deleted one stays deleted.
    bad = [f"{pid}/{size}" for pid in ctx.photos for size in ("full", "thumb")
           if (lambda r: r[0] != 200 or sha(r[1]) != ctx.photos[pid][size])(ctx.store_get(victim, pid, size))]
    checks.append((f"{victim} rebuilt its index ({len(ctx.photos)} photos read directly)", not bad,
                   f"missing or wrong on {victim}: {bad[:5]}"))
    if ctx.deleted_id:
        s, _ = ctx.store_get(victim, ctx.deleted_id)
        checks.append((f"deleted photo stays deleted on {victim}", s == 404, f"{victim} returned {s}"))

    pid, s = ctx.upload(9001)
    checks.append(("upload works after restart", pid is not None, f"upload returned {s}"))
    if pid:
        http("DELETE", f"{ctx.base}/photos/{pid}")
    return phases, checks


def cache_kill(ctx):
    checks = []
    hits_before = [0.0]
    phases, recovered = run_phases(
        ctx,
        fault=lambda: (log(f"docker kill {ctx.cache}"), docker("kill", ctx.cache)),
        heal=lambda: (log(f"docker start {ctx.cache}"), docker("start", ctx.cache),
                      hits_before.__setitem__(0, ctx.cache_hits())),
        fault_seconds=8,
        wait_recovered=lambda: ctx.wait_container_healthy(ctx.cache),
    )
    print_phases(phases)
    no_read_errors(phases, checks)
    checks.append(("reads served while the cache was down", phases["during"]["reads"] > 0,
                   "no read finished during the fault"))
    checks.append(("cache container is healthy again", recovered, f"{ctx.cache} not healthy within 60 s"))
    hits_after = ctx.cache_hits()
    checks.append(("cache is used again after restart", hits_after > hits_before[0],
                   f"haystack_cache_hits_total stayed at {hits_after:.0f}"))
    return phases, checks


def partition(ctx):
    victim = ctx.stores[0]
    checks = []
    upload_during = {}

    def cut():
        log(f"docker network disconnect {ctx.network} {victim}")
        docker("network", "disconnect", ctx.network, victim)

    def heal():
        # Uploads need every replica, so one during the partition is expected to fail (503).
        pid, s = ctx.upload(9002)
        upload_during["status"] = s
        if pid:
            http("DELETE", f"{ctx.base}/photos/{pid}")
        log(f"docker network connect {ctx.network} {victim}")
        docker("network", "connect", ctx.network, victim)

    phases, recovered = run_phases(ctx, cut, heal, fault_seconds=5,
                                   wait_recovered=lambda: ctx.wait_until(lambda: ctx.store_reachable(victim)))
    print_phases(phases)
    no_read_errors(phases, checks)
    log(f"upload during the partition returned {upload_during.get('status')} "
        "(expected 503: uploads need both stores)")
    checks.append((f"front end reaches {victim} again after healing", recovered,
                   f"{victim} unreachable 60 s after reconnecting"))

    # After healing, new writes must reach the store that was cut off.
    pid, s = ctx.upload(9003)
    checks.append(("upload works after healing", pid is not None, f"upload returned {s}"))
    if pid:
        st, _ = ctx.store_get(victim, pid)
        checks.append((f"new photo reached {victim}", st == 200, f"{victim} returned {st}"))
        http("DELETE", f"{ctx.base}/photos/{pid}")
    return phases, checks


RUNNERS = {"store-kill": store_kill, "cache-kill": cache_kill, "partition": partition}


# ---------------------------------------------------------------------------
# Main
# ---------------------------------------------------------------------------

def main():
    env = load_env(os.path.join(os.path.dirname(os.path.abspath(__file__)), "haystack.env"))
    ap = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    ap.add_argument("--base", default=env.get("BASE_URL", "http://localhost:8080"))
    ap.add_argument("--stores", default=env.get("STORE_CONTAINERS", "store1,store2"))
    ap.add_argument("--cache", default=env.get("CACHE_CONTAINER", "cache1"))
    ap.add_argument("--network", default=env.get("NETWORK", "haystack_net"))
    ap.add_argument("--frontend", default="frontend", help="container used to reach a store directly")
    ap.add_argument("--photos", type=int, default=20, help="test photos to upload")
    ap.add_argument("--only", default=",".join(SCENARIOS), help="comma-separated: " + ",".join(SCENARIOS))
    ap.add_argument("--json", help="write results to this file")
    a = ap.parse_args()
    a.stores = [s for s in a.stores.split(",") if s]
    chosen = [s for s in a.only.split(",") if s]
    unknown = [s for s in chosen if s not in RUNNERS]
    if unknown:
        ap.error(f"unknown scenario(s) {unknown}; choose from {list(SCENARIOS)}")

    ctx = Ctx(a)
    if http("GET", f"{ctx.base}/healthz")[0] != 200:
        sys.exit(f"{ctx.base}/healthz is not 200; start the system first: docker compose up -d --build --wait")

    print(f"Uploading {a.photos} test photos...")
    seed0 = int(time.time()) % 100000
    for i in range(a.photos):
        pid, s = ctx.upload(seed0 + i)
        if pid is None:
            sys.exit(f"upload failed with {s}; is every store up?")
        ctx.photos[pid] = {size: sha(ctx.read(pid, size)[1]) for size in ("full", "thumb")}
    ctx.deleted_id, _ = ctx.upload(seed0 + a.photos)
    ctx.read(ctx.deleted_id)  # warm the cache, then delete
    http("DELETE", f"{ctx.base}/photos/{ctx.deleted_id}")

    report, failed = {}, 0
    try:
        for name in chosen:
            print(f"\n== {name} ==")
            phases, checks = RUNNERS[name](ctx)
            for label, ok, why in checks:
                print(f"  {'PASS' if ok else 'FAIL'}  {label}" + ("" if ok else f"  ({why})"))
                failed += not ok
            report[name] = {"phases": phases,
                            "checks": [{"check": l, "pass": ok, "detail": "" if ok else why}
                                       for l, ok, why in checks]}
    finally:
        for pid in ctx.photos:
            http("DELETE", f"{ctx.base}/photos/{pid}")

    total = sum(len(r["checks"]) for r in report.values())
    print(f"\n{total - failed} passed, {failed} failed")
    if a.json:
        with open(a.json, "w") as f:
            json.dump(report, f, indent=2)
    sys.exit(1 if failed else 0)


if __name__ == "__main__":
    main()
