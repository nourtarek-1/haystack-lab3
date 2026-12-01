# Haystack Photo Store

A Haystack-style photo object store (Lab 3, Net-Centric Computing), based on
*Finding a needle in Haystack: Facebook's photo storage* (Beaver et al., OSDI 2010).

Photos are uploaded as PNG, resized to two WebP sizes (thumbnail and full),
written to two replica stores as needles in append-only volume files, and served
through a proxy with an in-memory cache in front of both the stores and the
directory.

## Contents

- [Architecture](#architecture)
- [Requirements](#requirements)
- [Run the system](#run-the-system)
- [Test with the course checker](#test-with-the-course-checker)
- [Test the API by hand](#test-the-api-by-hand)
- [Test the web interface (`web/index.html`)](#test-the-web-interface-webindexhtml)
- [Test Prometheus](#test-prometheus)
- [Test Grafana](#test-grafana)
- [Failure test script](#failure-test-script)
- [Failure tests by hand](#failure-tests-by-hand)
- [Resource limits](#resource-limits)
- [Run across two laptops](#run-across-two-laptops)
- [Unit tests](#unit-tests)
- [Stop and reset](#stop-and-reset)
- [Project layout](#project-layout)
- [Known limitations](#known-limitations)
- [Troubleshooting](#troubleshooting)

## Architecture

```
                 ┌──────────────┐  hit   ┌────────────────────────┐
  client ──────▶ │  frontend    │ ◀────▶ │ cache1 (Valkey)        │  photo cache
  :8080          │  (Go proxy)  │        └────────────────────────┘
                 │              │ miss   ┌────────────────────────┐   ┌──────────────────────┐
                 │              │ ─────▶ │ directory (Go) :8081   │ ◀▶│ directory-cache      │
                 │              │        │                        │   │ (Redis)              │
                 │              │        │                        │ ◀▶│ directory-db         │
                 │              │        └────────────────────────┘   │ (PostgreSQL)         │
                 │              │                                     └──────────────────────┘
                 │              │ ─────▶ store1 (Go) :8080   volume file on its own Docker volume
                 └──────────────┘ ─────▶ store2 (Go) :8080   volume file on its own Docker volume

  prometheus :9090 scrapes frontend, store1, store2, directory  ──▶  grafana :3000
```

| Container | Role | Port on your machine |
|---|---|---|
| `frontend` | Public API: upload, read, delete, resizing, photo-cache logic | **8080** |
| `cache1` | Photo cache (Valkey), cache-aside, 10 min TTL | – |
| `directory` | Maps each photo id to its two stores; assign/commit for uploads | – (8081 inside the network) |
| `directory-db` | PostgreSQL holding the directory's tables | – |
| `directory-cache` | Redis cache in front of PostgreSQL, 5 min TTL | – |
| `store1`, `store2` | Photo stores: append-only volume file + in-memory index | – (8080 inside the network) |
| `prometheus` | Collects metrics every 5 s | **9090** |
| `grafana` | Dashboards | **3000** |

All containers share the Docker network `haystack_net` and talk only over it.

**Read:** the frontend checks `cache1`. On a miss it asks the directory which
stores hold the photo, reads it from the first store that answers (500 ms
timeout per store, then it tries the next), puts a copy in `cache1`, and returns it.

**Upload:** the frontend resizes the PNG to a WebP thumbnail (≤160 px) and full
size (≤2048 px), asks the directory for a new id (`assign`), writes both sizes to
both stores, and only then records the photo in the directory (`commit`).

**Delete:** the directory marks the photo deleted, the frontend evicts both
sizes from `cache1`, and each store sets the deleted flag on its needles.
`POST /internal/compact` on a store later reclaims the space.

## Requirements

- Docker Desktop (or Docker Engine) with Docker Compose v2
- Python 3.9+ for `haystack_check.py` (standard library only)
- Go 1.24+ only if you want to run the unit tests outside Docker

The whole system uses about 250 MB of RAM.

## Run the system

From the repository root:

```bash
docker compose up -d --build --wait
```

`--wait` returns once every container is running and healthy. Check it:

```bash
docker compose ps                       # every container "Up", most "(healthy)"
curl http://localhost:8080/healthz      # ok
```

> Use the endpoints below, or the web page in `web/index.html`.

### Public API (port 8080)

| Request | Response |
|---|---|
| `POST /photos` with PNG bytes, `Content-Type: image/png` | `201` and `{"id": "<id>"}` |
| `GET /photos?ids=1,2,3` (at most 100 ids) | `200` and `{"photos":[{"id","full","thumb"}],"missing":[...]}`: the frontend asks the directory about each id and returns URLs for the photos that exist (step 1 of the lab's request path). Each URL names the photo's stores, as in the paper |
| `GET /photos/{id}?size=full` or `?size=thumb` | `200` and WebP bytes (`image/webp`); `404` if unknown or deleted. With `&stores=store1,store2` (as in the page URLs) a cache miss reads those stores without asking the directory; unknown store names give `400` |
| `DELETE /photos/{id}` | `204`; later reads return `404` |
| `GET /healthz` | `200` when the directory and at least one store answer |
| `GET /metrics` | Prometheus text, including `haystack_cache_hits_total` and `haystack_cache_misses_total` |

## Test with the course checker

All checks, including the fault tests (they kill, restart and disconnect containers):

```bash
python haystack_check.py --base http://localhost:8080 \
    --stores store1,store2 --cache cache1 --network haystack_net \
    --json result.json
```

On Windows PowerShell, put it on one line and use `python` instead of `python3`:

```powershell
python haystack_check.py --base http://localhost:8080 --stores store1,store2 --cache cache1 --network haystack_net --json result.json
```

Only the checks that don't need Docker:

```bash
python haystack_check.py --base http://localhost:8080
```

Expected result: `11 passed, 0 failed, 0 skipped`. Details go to `result.json`.
The values for these flags are also in `haystack.env`.

## Test the API by hand

Use `curl.exe` instead of `curl` in PowerShell. `photo.png` is any PNG file.

```bash
# Upload: returns {"id":"42"}
curl -X POST -H "Content-Type: image/png" --data-binary @photo.png http://localhost:8080/photos

# Ask for a page: URLs for the photos that exist, deleted/unknown ids under "missing"
curl "http://localhost:8080/photos?ids=42,43"
# {"photos":[{"id":"42","full":"/photos/42?stores=store1%2Cstore2&size=full",
#              "thumb":"/photos/42?stores=store1%2Cstore2&size=thumb"}],"missing":["43"]}

# Read both sizes; the thumbnail file is much smaller
curl -o full.webp  "http://localhost:8080/photos/42?size=full"
curl -o thumb.webp "http://localhost:8080/photos/42?size=thumb"

# Read again: haystack_cache_hits_total goes up
curl -s http://localhost:8080/metrics | grep haystack_cache

# Delete, then read: 404
curl -i -X DELETE http://localhost:8080/photos/42
curl -i "http://localhost:8080/photos/42?size=full"

# Compact a store (store ports aren't published, so run it inside the container)
docker exec store1 wget -qO- --post-data="" http://localhost:8080/internal/compact
# {"before_bytes":...,"after_bytes":...}
```

## Test the web interface (`web/index.html`)

`web/index.html` is a single page that uses the public API. It needs no server:
open the file directly in a browser (double-click it, or drag it into a browser
window) while the system is running.

1. **Connection.** The *API* box at the top says `http://localhost:8080` and the
   status pill turns green: **Connected**. If it says *Offline*, the system is
   not running (`docker compose ps`).
2. **Upload.** Drop one or more PNG files on *Add photos*, or click it to browse.
   Each upload appears under *Recent uploads* with its id. The page accepts PNG
   only.
3. **View.** Type an id under *View or delete by ID*, choose *Full* or *Thumb*,
   and press **View**. The image appears; the thumbnail is visibly smaller.
4. **Cache.** Turn on **Auto** under *Live metrics* (refreshes every 5 s). View
   the same photo several times: *Cache hits* goes up and the hit-rate ring
   fills.
5. **Delete.** Press **Delete** for that id, then **View** again: the page
   reports that the photo is not found, for both sizes.
6. **Session log** at the bottom lists every request and its result.

Notes:

- The metrics card shows totals since the `frontend` container last started,
  so it includes any traffic from the checker. `docker compose restart frontend`
  sets them back to 0 (photos are kept).
- *Recent uploads* only lists photos uploaded from this browser. *Clear list*
  forgets that list; it does not delete anything.
- If the page shows *Offline* while `curl http://localhost:8080/healthz` works,
  rebuild the frontend so it has the CORS headers the page needs:
  `docker compose up -d --build --wait frontend`.

The other pages in `web/` (`explain.html`, `simulator.html`, `bench.html`) are
standalone explanations and simulations; they don't call the running system.

## Test Prometheus

Open **http://localhost:9090**.

1. **Targets.** Go to *Status → Targets* (http://localhost:9090/targets). All
   four should be **UP**:

   | Job | Target |
   |---|---|
   | `frontend` | `frontend:8080` |
   | `stores` | `store1:8080`, `store2:8080` |
   | `directory` | `directory:8081` |

2. **Generate traffic**, for example by running the checker (above) or the load
   loop in [Test Grafana](#test-grafana). The queries use a 1-minute window, so
   they show values about a minute after traffic starts.

3. **Queries.** Open the *Graph* tab (http://localhost:9090/graph), paste a
   query, press **Execute**, and switch to **Graph**:

   | What | Query |
   |---|---|
   | Photo cache hit rate (0–1) | `rate(haystack_cache_hits_total[1m]) / (rate(haystack_cache_hits_total[1m]) + rate(haystack_cache_misses_total[1m]))` |
   | Directory cache hit rate (0–1) | `rate(haystack_directory_cache_hits_total[1m]) / (rate(haystack_directory_cache_hits_total[1m]) + rate(haystack_directory_cache_misses_total[1m]))` |
   | Median read latency (s) | `histogram_quantile(0.5, sum by (le) (rate(haystack_read_latency_seconds_bucket[1m])))` |
   | p99 read latency (s) | `histogram_quantile(0.99, sum by (le) (rate(haystack_read_latency_seconds_bucket[1m])))` |
   | Reads per second | `rate(haystack_read_latency_seconds_count[1m])` |
   | Disk reads per store read | `haystack_store_disk_reads_per_read` |
   | Volume file size per store | `haystack_store_volume_bytes` |

You can also read the raw metrics. These pages are plain text by design; they
are meant for Prometheus, not for people:

```bash
curl http://localhost:8080/metrics                               # frontend
docker exec directory wget -qO- http://localhost:8081/metrics    # directory
docker exec store1 wget -qO- http://localhost:8080/metrics       # store1
```

After editing `prometheus/prometheus.yml`: `docker compose restart prometheus`.
More detail is in `prometheus/readme`.

## Test Grafana

Open **http://localhost:3000** (no login), then *Dashboards → Haystack*, or go
straight to **http://localhost:3000/d/haystack**.

The dashboard has eleven panels, covering every metric the system exports:

| Panel | Shows |
|---|---|
| Cache hit rate | Share of reads served by the photo cache |
| Read latency (p50 / p99) | Median and 99th-percentile read time at the frontend |
| Reads per second (hits vs misses) | Photo-cache hits and misses per second |
| Disk reads per photo read | Store disk reads divided by **all** frontend reads, cache hits included, so it is below 1 when the cache works |
| Directory cache hit rate | Share of directory lookups served by Redis instead of PostgreSQL |
| Requests per second (reads, uploads, deletes) | `haystack_requests_total`: all photo requests the frontend handles |
| Upload latency (p50 / p99) | `haystack_write_latency_seconds`: resize, write to both stores, directory commit |
| Store reads per second | `haystack_store_reads_total` per store: reads that reached a volume file (cache misses) |
| Disk reads per read, per store (since start) | `haystack_store_disk_reads_per_read`: read calls on the volume file per photo read; 1.00 by design |
| Store volume size | `haystack_store_volume_bytes` per store: grows with uploads, drops after compaction |
| Compactions finished | `haystack_store_compactions_total` per store |

Panels are empty when there is no traffic (each one is a rate over the last
minute). The easiest way to fill them is `traffic.py`:

```bash
python3 traffic.py            # steady reads and uploads until Ctrl+C
python3 traffic.py --faults   # 7 one-minute phases: steady, cache down, cache back,
                              # store down, store back, delete + compact, steady
```

It prints the clock time each phase starts, so you can find it on the graphs.
Reads are skewed like real traffic (80% go to 10 popular photos) and there is
about one upload per second. `--rps` sets the read rate, `--phase` the phase
length in seconds.

Or keep reads going by hand:

**Bash (Git Bash, WSL, Linux, macOS):**

```bash
for i in $(seq 1 20); do
  curl -s -X POST -H "Content-Type: image/png" --data-binary @photo.png http://localhost:8080/photos
done > ids.txt

for round in $(seq 1 300); do
  grep -o '"id":"[0-9]*"' ids.txt | grep -o '[0-9]*' | while read id; do
    curl -s -o /dev/null "http://localhost:8080/photos/$id?size=thumb"
  done
  sleep 1
done
```

**PowerShell:**

```powershell
$ids = 1..20 | ForEach-Object { (Invoke-RestMethod -Method Post -Uri http://localhost:8080/photos -ContentType "image/png" -InFile .\photo.png).id }
1..300 | ForEach-Object { foreach ($id in $ids) { curl.exe -s -o NUL "http://localhost:8080/photos/$($id)?size=thumb" }; Start-Sleep 1 }
```

While the loop runs, try a fault in a second terminal and watch the graphs:

- `docker kill cache1`: the photo-cache hit rate drops to 0, latency rises, and
  the directory cache takes more lookups. `docker start cache1`: the hit rate
  recovers as the cache warms up again.
- `docker kill store1`: reads continue from `store2`. `docker start store1`.
- `docker exec frontend wget -qO- --post-data="" http://store1:8080/internal/compact`:
  after deleting some photos, *Store volume size* drops for `store1` and
  *Compactions finished* goes up.

For a screenshot, note the time of each fault so you can mark it on the graph.

The dashboard is stored in `grafana/provisioning/dashboards/haystack.json` and
loaded on start. Changes made only in the Grafana UI are lost when the container
is recreated; see `grafana/readme` to export them back to the file.

## Failure test script

`failure_test.py` runs the three failures from section 6 of the lab while a
background reader keeps reading photos through the front end. Unlike the course
checker, it does not retry reads, so every failed read is counted, and it reads
straight from the restarted store to show that it rebuilt its index.

```bash
python3 failure_test.py                         # all three, about 1 minute
python3 failure_test.py --only cache-kill       # store-kill, cache-kill or partition
python3 failure_test.py --json failures.json    # also save the results
```

It reads its defaults from `haystack.env`, uploads 20 test photos, and deletes
them at the end. Each failure prints reads, errors and p50/p99/max latency for
four phases (before, during, healing, after), then its checks:

| Failure | Checks |
|---|---|
| `store-kill` | No read errors in any phase; `store1` is healthy again; every photo can be read directly from `store1` and matches; a photo deleted before the kill is still 404 on `store1`; uploads work again |
| `cache-kill` | No read errors; reads are served while `cache1` is down (slower, about 0.9 s each); `haystack_cache_hits_total` rises again after it restarts |
| `partition` | No read errors; the front end reaches `store1` again after reconnecting; a new upload reaches `store1`. An upload during the cut returns 503, by design |

The script exits with status 1 if any check fails. Run it with a load on
Grafana open to see each failure on the graphs.

## Failure tests by hand

The checker runs these automatically; these commands let you show them live.
Keep reading a photo in another terminal (`curl "http://localhost:8080/photos/<id>?size=full"`)
while you do each one.

| Failure | Start | Heal | Expected |
|---|---|---|---|
| Store killed and restarted | `docker kill store1` | `docker start store1` | Reads continue from `store2`; `store1` rebuilds its index from its volume file on start |
| Photo cache killed | `docker kill cache1` | `docker start cache1` | Reads fall through to the stores with no errors (slower) |
| Store cut off from the network | `docker network disconnect haystack_net store1` | `docker network connect haystack_net store1` | Reads continue from `store2`; recovers after reconnecting |

Uploads need **both** stores, so they return `503` while a store is down or
cut off. Reads keep working.

To watch a store rebuild its index: `docker restart store1`, then
`docker logs store1`.

## Resource limits

The lab allows 4 GB of RAM and 20 GB of disk for the whole system. `docker-compose.yml` enforces this:

| Service | `mem_limit` | Other limit |
|---|---|---|
| frontend | 512 MB | `GOMEMLIMIT=400MiB` |
| directory | 128 MB | `GOMEMLIMIT=100MiB` |
| store1, store2 | 256 MB each | `GOMEMLIMIT=200MiB` |
| cache1 | 512 MB | `maxmemory 384mb`, `allkeys-lru` |
| directory-cache | 128 MB | `maxmemory 64mb`, `allkeys-lru` |
| directory-db | 512 MB | |
| prometheus | 256 MB | keeps metrics for 7 days or 1 GB |
| grafana | 256 MB | |
| nginx | 64 MB | |
| **Total** | **2,880 MB** | |

Every service rotates its logs (3 files of 10 MB). `GOMEMLIMIT` makes the Go garbage collector work harder near the limit instead of the container being killed, and the caches evict the least recently used entries when full.

Measured after uploading 3,000 photos (160×120 PNGs) through NGINX and reading both sizes back (0 errors, 30 s):

| | Measured |
|---|---|
| RAM, sum of each container's peak | about 360 MB |
| Store volumes | 108 MB each |
| PostgreSQL volume | 47 MB |
| Prometheus data | 3 MB |
| Container logs | 2 MB |
| Images | 1.6 GB |

Check it yourself while the system is under load:

```bash
docker stats
docker system df -v
```

## Run across two laptops

The grader uses the single-machine Compose file. For a demo across two laptops
on the same network (Wi-Fi, hotspot or Tailscale), for example with `store2` on
laptop B:

**Laptop B** (allow port 8080 through its firewall):

```bash
docker build -t haystack-store ./store
docker run -d --name store2 -p 8080:8080 -v store2_data:/data haystack-store
```

**Laptop A** (replace `192.168.1.20` with laptop B's IP):

```bash
docker compose up -d --build --wait directory cache1 store1 prometheus grafana
docker compose build frontend
docker run -d --name frontend --network haystack_net -p 8080:8080 \
  -e CACHE_ADDR=cache1:6379 -e DIRECTORY_URL=http://directory:8081 \
  -e "STORES=store1=http://store1:8080,store2=http://192.168.1.20:8080" \
  haystack-lab3-frontend
```

The image name `haystack-lab3-frontend` comes from the folder name; check it
with `docker images`. In this setup Prometheus shows `store2:8080` as DOWN,
because its config uses the container name.

## Unit tests

The store has unit tests for the needle format, volume reader and writer,
index, recovery, compaction and HTTP handlers:

```bash
cd store
go test ./...
```

## Stop and reset

```bash
docker compose down        # stop and remove containers; photos are kept in volumes
docker compose down -v     # also delete all photos, the directory database and volumes
```

## Project layout

```
docker-compose.yml       starts the whole system on one machine
haystack.env             PostgreSQL settings and the checker's values
haystack_check.py        course test script
failure_test.py          our failure tests (store kill, cache kill, partition)
traffic.py               steady traffic plus timed faults, to watch in Grafana
frontend/                public API: upload, read, delete, resizing, photo cache
directory/               photo id -> store names; PostgreSQL + Redis
store/                   needle format, volume files, in-memory index, compaction
web/                     browser pages (index.html uses the live API)
prometheus/              scrape configuration
grafana/provisioning/    data source and the Haystack dashboard
```

### Configuration

| Service | Variable | Default in Compose | Meaning |
|---|---|---|---|
| frontend | `STORES` | `store1=http://store1:8080,store2=http://store2:8080` | Name-to-address map for every store |
| frontend | `CACHE_ADDR` | `cache1:6379` | Photo cache |
| frontend | `DIRECTORY_URL` | `http://directory:8081` | Directory service |
| frontend | `CACHE_TTL` | `10m` | How long a photo stays in the cache |
| directory | `STORES` | `store1,store2` | Store names every new photo is written to |
| directory | `CACHE_ADDR` | `directory-cache:6379` | Directory cache |
| directory | `DATABASE_URL` | built from `haystack.env` | PostgreSQL address |
| store | `VOLUME_PATH` | `/data/vol_1.dat` | Volume file |
| store | `LISTEN_ADDR` | `:8080` | Listen address |
| store | `COMPACT_EVERY` | unset | Background compaction interval, e.g. `10m` |

## Known limitations

- Uploads need both stores; while one is down, uploads fail and reads continue.
- The directory is a single PostgreSQL instance with no replica.
- While `cache1` is down, each read takes about 1 s: the Redis client retries
  the connection before giving up.
- A read that is in progress during a delete can put the photo back in the
  cache, so it may be served until the cache TTL (10 min) expires.
- If an upload fails after a store has accepted the photo, the frontend sends a
  best-effort `DELETE /needles/{id}` to those stores so compaction can reclaim
  the bytes. If that cleanup also fails (for example the store is unreachable),
  the bytes stay; they are never served, because the id was not committed.
  Unfinished upload ids are removed from the directory after 10 minutes.
- Photo ids are sequential and the needle cookie is not checked, so ids can be
  guessed.
- A damaged record in the middle of a volume file makes the restart scan cut
  the file there, losing the records after it on that replica.

## Troubleshooting

| Symptom | Check |
|---|---|
| `localhost:8080/` returns 404 | Expected; use `/healthz`, `/photos/...` or `web/index.html` |
| `/healthz` returns 503 | `docker compose ps`; the directory or both stores are down |
| Web page says *Offline* | System not running, or the frontend was built before CORS was added: `docker compose up -d --build --wait frontend` |
| Grafana panels say *No data* | No traffic in the last minute; run the load loop. Check http://localhost:9090/targets |
| A Prometheus target is DOWN | That container is stopped: `docker compose ps` |
| `error getting credentials` during build (Git Bash) | Run the command from PowerShell, or add Docker's `resources/bin` folder to `PATH` |
| Port 8080, 3000 or 9090 already in use | Stop whatever uses it, or change the left side of `ports:` in `docker-compose.yml` |
