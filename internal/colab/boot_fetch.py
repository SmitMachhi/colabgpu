# boot_fetch.py: shared stdlib downloader, sha256 check, and hardware probe for remote boot scripts.
# Limits: prepended before boot_llama.py or boot_ninfer.py by boot.go; assumes Linux /proc/meminfo & nvidia-smi.
import collections, concurrent.futures, contextlib, hashlib, json, os, pathlib, re, shutil, signal, subprocess, sys, tarfile, threading, time
import urllib.error, urllib.parse, urllib.request

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(line_buffering=True)

def emit(stage, **kw): print("[colabgpu:progress] " + json.dumps({"stage": stage, **kw}), flush=True)
def fatal(msg, code=2): print("COLABGPU_FATAL: " + msg, flush=True); sys.exit(code)

def http_json(url, token=""):
    hdrs = {"User-Agent": "colabgpu", **({"Authorization": f"Bearer {token}"} if token else {})}
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers=hdrs), timeout=30) as r:
            return json.loads(r.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        hint = " (gated repo — set HF_TOKEN)" if e.code in (401, 403) and (token or "huggingface.co" in url) else ""
        fatal(f"HTTP {e.code} for {url}{hint}")
    except urllib.error.URLError as e:
        fatal(f"network error for {url}: {e.reason}")

def detect_cache_root():
    env = os.environ.get("COLABGPU_CACHE_DIR", "").strip()
    if env:
        return env
    drv = "/content/drive/MyDrive"
    return os.path.join(drv, "colabgpu_cache") if os.path.isdir(drv) and os.access(drv, os.W_OK) else ""

def verify_sha256(path, want):
    h = hashlib.sha256()
    with open(path, "rb") as f:
        while chunk := f.read(1 << 20):
            h.update(chunk)
    return h.hexdigest().lower() == want.strip().lower()

def parallel_range_fetch(url, dest, total, hdrs, stage, idx, of, start=0):
    rem = max(1, total - start)
    step, done_b, lock, stop = max(4 << 20, (rem + 11) // 12), [start], threading.Lock(), threading.Event()
    ranges = [(s, min(total - 1, s + step - 1)) for s in range(start, total, step)]
    def poll():
        last_b, last_t = start, time.monotonic()
        while not stop.wait(0.5):
            now = time.monotonic()
            emit(stage, file=os.path.basename(dest), done=done_b[0], total=total, bps=max(0, int((done_b[0] - last_b) / max(0.2, now - last_t))), idx=idx, of=of)
            last_b, last_t = done_b[0], now
    flags = os.O_CREAT | os.O_RDWR | (0 if start > 0 else os.O_TRUNC)
    fd = os.open(dest, flags, 0o644)
    try:
        os.ftruncate(fd, total)
        def fetch(rng):
            with urllib.request.urlopen(urllib.request.Request(url, headers={**hdrs, "Range": f"bytes={rng[0]}-{rng[1]}"}), timeout=60) as r:
                pos = rng[0]
                while chunk := r.read(262144):
                    os.pwrite(fd, chunk, pos)
                    pos += len(chunk)
                    with lock:
                        done_b[0] += len(chunk)
        threading.Thread(target=poll, daemon=True).start()
        with concurrent.futures.ThreadPoolExecutor(max_workers=12) as ex:
            list(ex.map(fetch, ranges))
    finally:
        stop.set(); os.close(fd)

def resume_or_stream_fetch(url, part, expected_bytes, hdrs):
    start = os.path.getsize(part) if os.path.isfile(part) else 0
    if expected_bytes > 0 and start >= expected_bytes:
        start = 0
    req_hdrs = {**hdrs, **({"Range": f"bytes={start}-"} if start > 0 else {})}
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers=req_hdrs), timeout=60) as r:
            mode = "ab" if start > 0 and r.status == 206 else "wb"
            with open(part, mode) as f:
                while chunk := r.read(262144):
                    f.write(chunk)
    except Exception as e:
        fatal(f"download failed for {url}: {e}")

def download_file(url, dest, expected_bytes=0, token="", stage="download", idx=1, of=1, cache_dir="", sha256=""):
    name, cached = os.path.basename(dest), os.path.join(cache_dir, stage, os.path.basename(dest)) if cache_dir else ""
    if expected_bytes > 0 and os.path.isfile(dest) and os.path.getsize(dest) == expected_bytes:
        if not sha256 or verify_sha256(dest, sha256):
            return emit(stage, file=name, done=expected_bytes, total=expected_bytes, idx=idx, of=of)
    if cached and os.path.isfile(cached) and (expected_bytes == 0 or os.path.getsize(cached) == expected_bytes):
        if not sha256 or verify_sha256(cached, sha256):
            os.makedirs(os.path.dirname(dest), exist_ok=True); shutil.copy2(cached, dest)
            return emit(stage, file=name, done=expected_bytes, total=expected_bytes, detail="cache hit (Google Drive)", idx=idx, of=of)
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    hdrs = {"User-Agent": "colabgpu", **({"Authorization": f"Bearer {token}"} if token else {})}
    final_url, ranges_ok, part = url, False, dest + ".part"
    if expected_bytes >= 16_777_216 and hasattr(os, "pwrite"):
        with contextlib.suppress(Exception), urllib.request.urlopen(urllib.request.Request(url, headers=hdrs, method="HEAD"), timeout=20) as r:
            final_url, ranges_ok = r.geturl(), "bytes" in r.headers.get("Accept-Ranges", "").lower()
    if ranges_ok:
        start = os.path.getsize(part) if os.path.isfile(part) and os.path.getsize(part) < expected_bytes else 0
        parallel_range_fetch(final_url, part, expected_bytes, hdrs, stage, idx, of, start)
    else:
        resume_or_stream_fetch(url, part, expected_bytes, hdrs)
    if sha256 and not verify_sha256(part, sha256):
        with contextlib.suppress(OSError): os.remove(part)
        fatal(f"sha256 mismatch for {name}")
    os.replace(part, dest)
    emit(stage, file=name, done=expected_bytes or os.path.getsize(dest), total=expected_bytes or os.path.getsize(dest), bps=0, idx=idx, of=of)
    if cached and expected_bytes > 0 and shutil.disk_usage(cache_dir).free > expected_bytes + 1_000_000_000:
        with contextlib.suppress(OSError):
            os.makedirs(os.path.dirname(cached), exist_ok=True); shutil.copy2(dest, cached + ".tmp"); os.replace(cached + ".tmp", cached)

def detect_hardware():
    vram_bytes, gpu_name, mem_avail = 0, "CPU", 0
    with contextlib.suppress(Exception):
        p = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"], text=True).strip().splitlines()[0].split(",")
        gpu_name, vram_bytes = p[0].strip(), int(float(p[1].strip())) * 1024 * 1024
    with contextlib.suppress(Exception), open("/proc/meminfo") as f:
        mem_avail = next((int(l.split()[1]) * 1024 for l in f if l.startswith("MemAvailable:")), 0)
    mounts = [p for p in ("/content", "/tmp", os.getcwd()) if os.path.isdir(p)]
    override = os.environ.get("COLABGPU_MOUNT", "").strip()
    if override and not os.path.isdir(override):
        fatal(f"COLABGPU_MOUNT {override} is not a directory")
    best_mount = override or max(mounts, key=lambda p: shutil.disk_usage(p).free)
    free_disk = shutil.disk_usage(best_mount).free
    emit("hardware", gpu=gpu_name, vram_gb=round(vram_bytes/1e9, 1), ram_gb=round(mem_avail/1e9, 1), disk_gb=round(free_disk/1e9, 1))
    return vram_bytes, mem_avail, best_mount, free_disk

def kill_old_boot():
    boot_pid = "/tmp/colabgpu_boot.pid"
    with contextlib.suppress(OSError, ValueError):
        old = int(pathlib.Path(boot_pid).read_text().strip())
        if old != os.getpid():
            os.kill(old, signal.SIGTERM); time.sleep(0.3)
    with contextlib.suppress(OSError):
        pathlib.Path(boot_pid).write_text(str(os.getpid()))

def stop_existing_server(port, pid_file, bin_name="llama-server"):
    killed = subprocess.call(["pkill", "-f", f"{bin_name}.*--port {port}"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0 if shutil.which("pkill") else False
    for pf in {pid_file, "/tmp/colabgpu_llama.pid", "/tmp/colabgpu_ninfer.pid"}:
        with contextlib.suppress(OSError, ValueError):
            os.kill(int(pathlib.Path(pf).read_text().strip()), signal.SIGTERM); killed = True
        with contextlib.suppress(OSError): os.remove(pf)
    if killed: time.sleep(0.5)
