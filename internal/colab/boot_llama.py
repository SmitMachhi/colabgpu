import collections, concurrent.futures, contextlib, json, os, pathlib, re, shutil, signal, subprocess, sys, tarfile, threading, time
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
        fatal(f"HTTP {e.code} for {url}" + (" (gated repo — set HF_TOKEN)" if e.code in (401, 403) else ""))

def detect_cache_root():
    env = os.environ.get("COLABGPU_CACHE_DIR", "").strip()
    if env:
        return env
    drv = "/content/drive/MyDrive"
    return os.path.join(drv, "colabgpu_cache") if os.path.isdir(drv) and os.access(drv, os.W_OK) else ""

def parallel_range_fetch(url, dest, total, hdrs, stage, idx, of):
    step, done_b, lock, stop = max(4 << 20, (total + 11) // 12), [0], threading.Lock(), threading.Event()
    ranges = [(s, min(total - 1, s + step - 1)) for s in range(0, total, step)]
    def poll():
        last_b, last_t = 0, time.monotonic()
        while not stop.wait(0.5):
            now = time.monotonic()
            emit(stage, file=os.path.basename(dest), done=done_b[0], total=total, bps=max(0, int((done_b[0] - last_b) / max(0.2, now - last_t))), idx=idx, of=of)
            last_b, last_t = done_b[0], now
    fd = os.open(dest, os.O_CREAT | os.O_RDWR | os.O_TRUNC, 0o644)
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

def download_file(url, dest, expected_bytes=0, token="", stage="download", idx=1, of=1, cache_dir=""):
    name, cached = os.path.basename(dest), os.path.join(cache_dir, stage, os.path.basename(dest)) if cache_dir else ""
    if expected_bytes > 0 and os.path.isfile(dest) and os.path.getsize(dest) == expected_bytes:
        return emit(stage, file=name, done=expected_bytes, total=expected_bytes, idx=idx, of=of)
    if cached and os.path.isfile(cached) and (expected_bytes == 0 or os.path.getsize(cached) == expected_bytes):
        os.makedirs(os.path.dirname(dest), exist_ok=True)
        shutil.copy2(cached, dest)
        return emit(stage, file=name, done=expected_bytes, total=expected_bytes, detail="cache hit (Google Drive)", idx=idx, of=of)
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    hdrs = {"User-Agent": "colabgpu", **({"Authorization": f"Bearer {token}"} if token else {})}
    final_url, ranges_ok = url, False
    if expected_bytes >= 16_777_216:
        with contextlib.suppress(Exception), urllib.request.urlopen(urllib.request.Request(url, headers=hdrs, method="HEAD"), timeout=20) as r:
            final_url, ranges_ok = r.geturl(), "bytes" in r.headers.get("Accept-Ranges", "").lower()
    if ranges_ok:
        parallel_range_fetch(final_url, dest, expected_bytes, hdrs, stage, idx, of)
    elif subprocess.call(["curl", "-fsSL", "-C", "-", "-o", dest] + (["-H", f"Authorization: Bearer {token}"] if token else []) + [url]) != 0:
        fatal(f"download failed for {url}")
    emit(stage, file=name, done=expected_bytes, total=expected_bytes, bps=0, idx=idx, of=of)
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
    best_mount = max((p for p in ("/content", "/tmp", "/root") if os.path.isdir(p)), key=lambda p: shutil.disk_usage(p).free)
    free_disk = shutil.disk_usage(best_mount).free
    emit("hardware", gpu=gpu_name, vram_gb=round(vram_bytes/1e9, 1), ram_gb=round(mem_avail/1e9, 1), disk_gb=round(free_disk/1e9, 1))
    return vram_bytes, mem_avail, best_mount, free_disk

def find_llama_bin(bin_root):
    hits = [(r, fn) for r, _, fs in os.walk(bin_root) for fn in fs]
    return next((os.path.join(r, fn) for r, fn in hits if fn == "llama-server"), None), sorted({r for r, fn in hits if ".so" in fn})

def ensure_llama_server(mount, cache_dir=""):
    bin_root = os.path.join(mount, "colabgpu_bin")
    srv, libs = find_llama_bin(bin_root)
    if not srv:
        emit("runtime", detail="Checking llama.cpp CUDA 12.8 release...")
        assets = []
        for rel in http_json("https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=5"):
            hits = [a for a in rel.get("assets", []) if re.match(r"(cudart-)?llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])]
            if any(a["name"].startswith("llama-") for a in hits):
                assets = sorted(hits, key=lambda a: a["name"].startswith("llama-")); break
        if not assets:
            fatal("no ubuntu CUDA 12.8 llama.cpp release found")
        os.makedirs(bin_root, exist_ok=True)
        for idx, a in enumerate(assets, 1):
            tgz = os.path.join(bin_root, a["name"])
            download_file(a["browser_download_url"], tgz, a["size"], "", "runtime", idx, len(assets), cache_dir)
            emit("runtime", detail=f"Extracting {a['name']}...")
            with tarfile.open(tgz, "r:gz") as tf: tf.extractall(bin_root, **({"filter": "tar"} if hasattr(tarfile, "tar_filter") else {}))
            os.remove(tgz)
        srv, libs = find_llama_bin(bin_root)
        if not srv: fatal("llama-server missing after extraction")
    os.chmod(srv, 0o755)
    return srv, libs

PID_FILE = "/tmp/colabgpu_llama.pid"
AUX_SUBS = ("mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab", "-lora", "_lora", "lora.", "adapter", "cvector", "control-vector", "projector", "/speculative", "speculative-")

def stop_existing_server(port):
    killed = subprocess.call(["pkill", "-f", f"llama-server.*--port {port}"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0
    with contextlib.suppress(OSError, ValueError):
        os.kill(int(pathlib.Path(PID_FILE).read_text().strip()), signal.SIGTERM); killed = True
    with contextlib.suppress(OSError): os.remove(PID_FILE)
    if killed: time.sleep(0.5)

def pick_gguf_candidates(repo, quant_filter, vram_bytes=0, mem_avail=0, free_disk=0, hf_token=""):
    meta = http_json(f"https://huggingface.co/api/models/{repo}?blobs=true", hf_token)
    groups = collections.defaultdict(list)
    for s in meta.get("siblings", []):
        fn, sz = s.get("rfilename", ""), int(s.get("size") or 0)
        low = fn.lower()
        if not low.endswith(".gguf") or sz <= 0 or any(x in low for x in AUX_SUBS) or (quant_filter and quant_filter.lower() not in low):
            continue
        groups[re.sub(r"-\d{5}-of-\d{5}\.gguf$", "", fn, flags=re.I)].append((fn, sz))
    gsize = lambda k: sum(x[1] for x in groups[k])
    if not quant_filter and len(groups) > 1:
        max_sz = max(gsize(k) for k in groups)
        groups = {k: v for k, v in groups.items() if max_sz < 1_000_000_000 or gsize(k) >= max_sz * 0.05}
    if not groups:
        fatal(f"no matching GGUF files in {repo}")
    mem_lim = max(0, vram_bytes + mem_avail - 2_000_000_000) if mem_avail > 0 else 0
    fits_vm = lambda k: (free_disk <= 0 or gsize(k) <= free_disk - 2_000_000_000) and (mem_lim <= 0 or gsize(k) <= mem_lim)
    fit = sorted((k for k in groups if vram_bytes > 0 and gsize(k) <= vram_bytes * 0.80 and fits_vm(k)), key=gsize, reverse=True)
    q4 = sorted((k for k in groups if "q4" in k.lower() and fits_vm(k)), key=gsize)
    mem = sorted((k for k in groups if fits_vm(k)), key=gsize, reverse=True)
    order = list(dict.fromkeys(fit + q4 + mem + sorted(groups.keys(), key=gsize) if not quant_filter else sorted(groups.keys(), key=gsize)))
    return [(sorted(groups[k]), gsize(k)) for k in order[:3]]

def is_runnable_gguf(path):
    with open(path, "rb") as f: head = f.read(8192)
    return head[:4] == b"GGUF" and not any(t in head for t in (b"general.type\x08\x00\x00\x00\x07\x00\x00\x00\x00\x00\x00\x00adapter", b"general.type\x08\x00\x00\x00\x07\x00\x00\x00\x00\x00\x00\x00imatrix"))

def start_llama_server(srv, model_path, repo, ctx_len, port, total_size, vram_bytes, env, fixed=False):
    emit("load", detail="Loading model weights into GPU...")
    base = [srv, "-m", model_path, "--alias", repo, "--host", "127.0.0.1", "--port", str(port), "--jinja", "-np", "1"]
    kv = ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"]
    profiles = (lambda ps: [ps[1]] if fixed else ps)([["-ngl", "999", "-c", "0"] + kv, ["-ngl", "999", "-c", str(ctx_len)] + kv, ["-ngl", "999", "-c", "65536"] + kv, ["-ngl", "999", "-c", "32768"] + kv, ["-ngl", "999", "-c", "8192"]] if vram_bytes > 0 and total_size <= vram_bytes * 0.85 else [["-ngl", "999", "--cpu-moe", "-c", "0"] + kv, ["-ngl", "999", "--cpu-moe", "-c", str(ctx_len)] + kv, ["-ngl", "999", "--cpu-moe", "-c", "65536"] + kv, ["-ngl", "999", "--cpu-moe", "-c", "32768"] + kv, ["-ngl", "999", "--cpu-moe", "-c", "8192"], ["-ngl", "32", "-c", "8192"], ["-ngl", "0", "-c", "4096"]])
    rc, tail, bad_file = 1, collections.deque(maxlen=40), False
    for idx, extra in enumerate(profiles):
        if idx > 0:
            emit("load", detail=f"Retrying lighter GPU offload ({idx+1}/{len(profiles)})...")
        t0, _ = time.monotonic(), tail.clear()
        proc = subprocess.Popen(base + extra, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
        with contextlib.suppress(OSError):
            pathlib.Path(PID_FILE).write_text(str(proc.pid))
        for line in proc.stdout:
            tail.append(line.rstrip())
        rc = proc.wait()
        txt = "\n".join(tail).lower()
        bad_file = rc != 0 and (time.monotonic() - t0) < 15 and "unknown model architecture" not in txt and "out of memory" not in txt and "alloc" not in txt and ("key not found in model" in txt or "failed to load model" in txt)
        if rc == 0 or bad_file or (time.monotonic() - t0) >= 90:
            break
    return rc, tail, bad_file

def main():
    repo_arg, ctx_len, port, fixed = sys.argv[1].strip().strip("'\""), int(sys.argv[2]), int(sys.argv[3]), len(sys.argv) > 4 and sys.argv[4] == "fixed"
    repo, quant = (repo_arg.split(":", 1) + [""])[:2]
    hf_token, cache_dir = os.environ.get("HF_TOKEN", "").strip(), detect_cache_root()
    stop_existing_server(port)
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    cands = pick_gguf_candidates(repo, quant, vram_bytes, mem_avail, free_disk, hf_token)
    mem_lim = max(0, vram_bytes + mem_avail - 2_000_000_000) if mem_avail > 0 else 0
    fit_cands = [(fs, sz) for fs, sz in cands if sz <= free_disk - 2_000_000_000 and (mem_lim <= 0 or sz <= mem_lim)]
    if not fit_cands:
        fatal(f"GGUF size ({cands[0][1]/1e9:.1f} GB) exceeds VM limits ({free_disk/1e9:.1f} GB disk, {mem_lim/1e9:.1f} GB usable mem)")
    srv, libs = ensure_llama_server(mount, cache_dir)
    env = {**os.environ, **({"LD_LIBRARY_PATH": ":".join(libs) + (":" + os.environ["LD_LIBRARY_PATH"] if os.environ.get("LD_LIBRARY_PATH") else "")} if libs else {})}
    for cidx, (files, total_size) in enumerate(fit_cands):
        more = not quant and cidx + 1 < len(fit_cands)
        emit("select", file=files[0][0], total=total_size, of=len(files))
        local_files = [os.path.join(mount, "colabgpu_models", fn) for fn, _ in files]
        for idx, ((fn, sz), dest) in enumerate(zip(files, local_files), 1):
            download_file(f"https://huggingface.co/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, sz, hf_token, "download", idx, len(files), cache_dir)
        if not is_runnable_gguf(local_files[0]):
            if more: emit("load", detail=f"Self-healing: skipping non-model GGUF {os.path.basename(local_files[0])}, trying next..."); continue
            fatal(f"{os.path.basename(local_files[0])} is not a runnable LLM GGUF")
        rc, tail, bad_file = start_llama_server(srv, local_files[0], repo, ctx_len, port, total_size, vram_bytes, env, fixed)
        if rc == 0: return
        if bad_file and more: emit("load", detail=f"Self-healing: {os.path.basename(local_files[0])} failed to load, trying next quant..."); continue
        fatal("llama-server exited " + str(rc) + "\n" + "\n".join(tail), rc)
main()
