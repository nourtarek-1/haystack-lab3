#!/usr/bin/env python3
"""Send steady traffic to the Haystack system so the Grafana dashboard has
something to show, and optionally inject faults at known times.

    python3 traffic.py                 # steady traffic only, until Ctrl+C
    python3 traffic.py --faults        # steady, cache down, store down,
                                       # delete + compact, steady again
    python3 traffic.py --faults --phase 90 --rps 40

Every phase lasts --phase seconds (default 60, so each 1-minute rate on the
dashboard settles inside a phase). The script prints the clock time at which
each phase starts: use it to find the phase on the graphs.

Reads are skewed like real photo traffic: 80% go to the 10 most popular photos
(mostly cache hits), 20% to the rest (more misses). 70% ask for the thumbnail.
About one upload per second keeps the upload panels alive.

Needs only Python 3.9+ and the docker CLI (for --faults). Run it from the repo
root while the system is up (docker compose up -d --wait).
"""
import argparse
import json
import random
import struct
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request
import zlib


# ---------------------------------------------------------------------------
# helpers
# ---------------------------------------------------------------------------

def make_png(seed, w, h):
    """A random-noise PNG; noise does not compress, so sizes are realistic."""
    rnd = random.Random(seed)
    rows = b"".join(b"\x00" + rnd.randbytes(w * 3) for _ in range(h))

    def chunk(tag, data):
        return (struct.pack(">I", len(data)) + tag + data
                + struct.pack(">I", zlib.crc32(tag + data) & 0xFFFFFFFF))

    return (b"\x89PNG\r\n\x1a\n"
            + chunk(b"IHDR", struct.pack(">IIBBBBB", w, h, 8, 2, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(rows, 1))
            + chunk(b"IEND", b""))


def http(method, url, body=None, ctype=None, timeout=10):
    req = urllib.request.Request(url, data=body, method=method)
    if ctype:
        req.add_header("Content-Type", ctype)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as r:
            return r.status, r.read()
    except urllib.error.HTTPError as e:
        return e.code, b""
    except OSError:
        return 0, b""


def docker(*args):
    subprocess.run(["docker", *args], check=False,
                   stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)


def log(msg):
    print(f"{time.strftime('%H:%M:%S')}  {msg}", flush=True)


# ---------------------------------------------------------------------------
# traffic
# ---------------------------------------------------------------------------

class Traffic:
    def __init__(self, base, rps):
        self.base = base.rstrip("/")
        self.rps = rps
        self.ids = []              # live photo ids, most popular first
        self.lock = threading.Lock()
        self.stop = threading.Event()
        self.ok = self.err = self.uploads = 0

    def upload(self, seed, w=320, h=240):
        st, body = http("POST", self.base + "/photos", make_png(seed, w, h), "image/png", 30)
        if st == 201:
            return json.loads(body)["id"]
        return None

    def pick(self):
        with self.lock:
            ids = list(self.ids)
        if not ids:
            return None
        if len(ids) > 10 and random.random() < 0.2:
            return random.choice(ids[10:])     # long tail: mostly misses
        return random.choice(ids[:10])         # popular: mostly hits

    def reader(self):
        gap = 4 / self.rps                     # 4 reader threads share --rps
        while not self.stop.is_set():
            pid = self.pick()
            if pid is not None:
                size = "thumb" if random.random() < 0.7 else "full"
                st, _ = http("GET", f"{self.base}/photos/{pid}?size={size}")
                if st == 200:
                    self.ok += 1
                else:
                    self.err += 1
            self.stop.wait(gap)

    def uploader(self):
        seed = 10_000
        while not self.stop.is_set():
            seed += 1
            pid = self.upload(seed, 160, 120)
            if pid:
                self.uploads += 1
                with self.lock:
                    self.ids.append(pid)
            self.stop.wait(1)

    def start(self):
        for _ in range(4):
            threading.Thread(target=self.reader, daemon=True).start()
        threading.Thread(target=self.uploader, daemon=True).start()

    def report(self, name):
        log(f"   end of {name}: {self.ok} reads ok, {self.err} read errors, {self.uploads} uploads")
        self.ok = self.err = 0


# ---------------------------------------------------------------------------
# main
# ---------------------------------------------------------------------------

def main():
    ap = argparse.ArgumentParser(description=__doc__, formatter_class=argparse.RawDescriptionHelpFormatter)
    ap.add_argument("--base", default="http://localhost:8080", help="public URL (NGINX)")
    ap.add_argument("--rps", type=float, default=20, help="photo reads per second (default 20)")
    ap.add_argument("--phase", type=int, default=60, help="seconds per phase (default 60)")
    ap.add_argument("--faults", action="store_true", help="also kill the cache, kill a store, and compact")
    ap.add_argument("--cache", default="cache1", help="cache container to kill")
    ap.add_argument("--store", default="store1", help="store container to kill")
    ap.add_argument("--stores", default="store1,store2", help="stores to compact")
    a = ap.parse_args()

    t = Traffic(a.base, a.rps)
    st, _ = http("GET", a.base + "/healthz")
    if st != 200:
        sys.exit(f"{a.base}/healthz returned {st or 'no answer'}; start the system first")

    log("uploading 30 photos (320x240) to read...")
    for i in range(30):
        pid = t.upload(i)
        if pid:
            t.ids.append(pid)
    log(f"   {len(t.ids)} photos uploaded")
    t.start()

    def phase(name, seconds):
        log(f"PHASE {name}")
        t.stop.wait(seconds)
        t.report(name)

    try:
        if not a.faults:
            log("PHASE steady (Ctrl+C to stop)")
            while True:
                t.stop.wait(a.phase)
                t.report("steady")

        phase("1 steady", a.phase)

        log(f"   docker kill {a.cache}")
        docker("kill", a.cache)
        phase("2 cache down", a.phase)
        log(f"   docker start {a.cache}")
        docker("start", a.cache)
        phase("3 cache back, warming up", a.phase)

        log(f"   docker kill {a.store}")
        docker("kill", a.store)
        phase("4 store down", a.phase)
        log(f"   docker start {a.store}")
        docker("start", a.store)
        phase("5 store back", a.phase)

        # Delete the 30 large photos, then compact: the volume size drops.
        with t.lock:
            big, t.ids = t.ids[:30], t.ids[30:]
        log(f"   deleting {len(big)} large photos, then compacting {a.stores}")
        for pid in big:
            http("DELETE", f"{a.base}/photos/{pid}")
        for s in a.stores.split(","):
            docker("exec", "frontend", "wget", "-qO-", "--post-data=",
                   f"http://{s}:8080/internal/compact")
        phase("6 after delete + compaction", a.phase)

        phase("7 steady", a.phase)
        log("done")
    except KeyboardInterrupt:
        log("stopped")
    finally:
        t.stop.set()


if __name__ == "__main__":
    main()
