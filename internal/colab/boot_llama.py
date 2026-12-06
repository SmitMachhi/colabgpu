import collections, contextlib, json, os, pathlib, re, shutil, signal, subprocess, sys, tarfile, threading, time
import urllib.error, urllib.parse, urllib.request

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(line_buffering=True)

def emit(stage, **kw):
    print("[colabllm:progress] " + json.dumps({"stage": stage, **kw}), flush=True)

def fatal(msg, code=2):
    print("COLABLLM_FATAL: " + msg, flush=True)
    sys.exit(code)

def http_json(url, token=""):
    hdrs = {"User-Agent": "colabllm", **({"Authorization": f"Bearer {token}"} if token else {})}
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers=hdrs), timeout=30) as r:
            return json.loads(r.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        msg = " (gated/private repo — accept terms & set HF_TOKEN)" if e.code in (401, 403) else ""
        fatal(f"HTTP {e.code} for {url}{msg}")

def download_file(url, dest, expected_bytes=0, token="", stage="download", idx=1, of=1):
    name, auth_hdr, stop = os.path.basename(dest), f"Authorization: Bearer {token}", threading.Event()
    if expected_bytes > 0 and os.path.isfile(dest) and os.path.getsize(dest) == expected_bytes:
        emit(stage, file=name, done=expected_bytes, total=expected_bytes, idx=idx, of=of)
        return
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    def poll():
        last_b, last_t = 0, time.monotonic()
        while not stop.wait(1.0):
            done = 0
            with contextlib.suppress(FileNotFoundError):
                sz = os.path.getsize(dest)
                done = min(expected_bytes, sz) if expected_bytes > 0 else sz
            now = time.monotonic()
            bps = max(0, int((done - last_b) / max(0.2, now - last_t)))
            last_b, last_t = done, now
            emit(stage, file=name, done=done, total=expected_bytes, bps=bps, idx=idx, of=of)
    threading.Thread(target=poll, daemon=True).start()
    try:
        aria = ["aria2c", "-x", "16", "-s", "16", "-k", "16M", "--file-allocation=none", "--allow-overwrite=true", "--console-log-level=error", "--summary-interval=0", "-d", os.path.dirname(dest), "-o", name] + ([f"--header={auth_hdr}"] if token else []) + [url]
        rc = subprocess.call(aria) if shutil.which("aria2c") else 1
        if rc != 0:
            rc = subprocess.call(["curl", "-fsSL", "-C", "-", "-o", dest] + (["-H", auth_hdr] if token else []) + [url])
        if rc != 0:
            fatal(f"download failed ({rc}) for {url}{' (gated/private repo — check HF_TOKEN)' if rc == 22 else ''}", rc)
        emit(stage, file=name, done=expected_bytes, total=expected_bytes, bps=0, idx=idx, of=of)
    finally:
        stop.set()

def detect_hardware():
    vram_bytes, gpu_name, mem_avail = 0, "CPU", 0
    with contextlib.suppress(Exception):
        p = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"], text=True).strip().splitlines()[0].split(",")
        gpu_name, vram_bytes = p[0].strip(), int(float(p[1].strip())) * 1024 * 1024
    with contextlib.suppress(Exception):
        with open("/proc/meminfo") as f:
            mem_avail = next((int(l.split()[1]) * 1024 for l in f if l.startswith("MemAvailable:")), 0)
    best_mount = max((p for p in ("/content", "/tmp", "/root") if os.path.isdir(p)), key=lambda p: shutil.disk_usage(p).free)
    free_disk = shutil.disk_usage(best_mount).free
    emit("hardware", gpu=gpu_name, vram_gb=round(vram_bytes/1e9, 1), ram_gb=round(mem_avail/1e9, 1), disk_gb=round(free_disk/1e9, 1))
    return vram_bytes, mem_avail, best_mount, free_disk

def find_llama_bin(bin_root):
    hits = [(r, fn) for r, _, fs in os.walk(bin_root) for fn in fs]
    return next((os.path.join(r, fn) for r, fn in hits if fn == "llama-server"), None), sorted({r for r, fn in hits if ".so" in fn})

def ensure_llama_server(mount):
    bin_root = os.path.join(mount, "colabllm_bin")
    srv, libs = find_llama_bin(bin_root)
    if not srv:
        emit("runtime", detail="Checking llama.cpp CUDA 12.8 release...")
        assets = []
        for rel in http_json("https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=5"):
            hits = [a for a in rel.get("assets", []) if re.match(r"(cudart-)?llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])]
            if any(a["name"].startswith("llama-") for a in hits):
                assets = sorted(hits, key=lambda a: a["name"].startswith("llama-"))
                break
        if not assets:
            fatal("no ubuntu CUDA 12.8 llama.cpp release found")
        os.makedirs(bin_root, exist_ok=True)
        for idx, a in enumerate(assets, 1):
            tgz = os.path.join(bin_root, a["name"])
            download_file(a["browser_download_url"], tgz, a["size"], "", "runtime", idx, len(assets))
            emit("runtime", detail=f"Extracting {a['name']}...")
            with tarfile.open(tgz, "r:gz") as tf:
                tf.extractall(bin_root)
            os.remove(tgz)
        srv, libs = find_llama_bin(bin_root)
    if not srv:
        fatal("llama-server missing after extraction")
    os.chmod(srv, 0o755)
    return srv, libs

PID_FILE = "/tmp/colabllm_llama.pid"

def stop_existing_server(port):
    killed = subprocess.call(["pkill", "-f", f"llama-server.*--port {port}"], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL) == 0
    with contextlib.suppress(OSError, ValueError):
        os.kill(int(pathlib.Path(PID_FILE).read_text().strip()), signal.SIGTERM)
        killed = True
    with contextlib.suppress(OSError):
        os.remove(PID_FILE)
    if killed:
        time.sleep(0.5)

AUX_SUBS = ("mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab", "-lora", "_lora", "lora.", "adapter", "cvector", "control-vector", "projector", "/speculative", "speculative-")

def pick_gguf_candidates(repo, quant_filter, vram_bytes=0, hf_token=""):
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
    fit = sorted((k for k in groups if vram_bytes > 0 and gsize(k) <= vram_bytes * 0.80), key=gsize, reverse=True)
    q4 = sorted((k for k in groups if "q4" in k.lower()), key=gsize)
    rest = sorted(groups.keys(), key=gsize)
    order = list(dict.fromkeys(fit + q4 + rest if not quant_filter else rest))
    return [(sorted(groups[k]), gsize(k)) for k in order[:3]]

def is_runnable_gguf(path):
    with open(path, "rb") as f:
        head = f.read(8192)
    return head[:4] == b"GGUF" and not any(t in head for t in (b"general.type\x08\x00\x00\x00\x07\x00\x00\x00\x00\x00\x00\x00adapter", b"general.type\x08\x00\x00\x00\x07\x00\x00\x00\x00\x00\x00\x00imatrix"))

def start_llama_server(srv, model_path, repo, ctx_len, port, total_size, vram_bytes, env):
    emit("load", detail="Loading model weights into GPU...")
    base = [srv, "-m", model_path, "--alias", repo, "--host", "127.0.0.1", "--port", str(port), "--jinja"]
    profiles = [["-ngl", "999", "-c", str(ctx_len)], ["-ngl", "999", "-c", "8192"], ["-ngl", "999", "-c", "4096"]] if vram_bytes > 0 and total_size <= vram_bytes * 0.85 else [["-ngl", "999", "--cpu-moe", "-c", "8192"], ["-ngl", "32", "-c", "4096"], ["-ngl", "0", "-c", "4096"]]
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
        bad_file = rc != 0 and (time.monotonic() - t0) < 15 and "unknown model architecture" not in txt and ("key not found in model" in txt or "failed to load model" in txt)
        if rc == 0 or bad_file or (time.monotonic() - t0) >= 90:
            break
    return rc, tail, bad_file

def main():
    repo_arg, ctx_len, port = sys.argv[1].strip().strip("'\""), int(sys.argv[2]), int(sys.argv[3])
    repo, quant = (repo_arg.split(":", 1) + [""])[:2]
    hf_token = os.environ.get("HF_TOKEN", "").strip()
    stop_existing_server(port)
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    cands = pick_gguf_candidates(repo, quant, vram_bytes, hf_token)
    subprocess.call(["sh", "-c", "command -v aria2c >/dev/null || (apt-get update -qq && apt-get install -y -qq aria2 >/dev/null 2>&1 || true)"])
    srv, libs = ensure_llama_server(mount)
    env = {**os.environ, **({"LD_LIBRARY_PATH": ":".join(libs) + (":" + os.environ["LD_LIBRARY_PATH"] if os.environ.get("LD_LIBRARY_PATH") else "")} if libs else {})}
    for cidx, (files, total_size) in enumerate(cands):
        more = not quant and cidx + 1 < len(cands)
        too_big = total_size > free_disk - 2_000_000_000 or (mem_avail > 0 and total_size > vram_bytes + mem_avail)
        if too_big and more:
            continue
        if too_big:
            fatal(f"GGUF size ({total_size/1e9:.1f} GB) exceeds VM limits ({free_disk/1e9:.1f} GB disk, {(vram_bytes+mem_avail)/1e9:.1f} GB mem)")
        emit("select", file=files[0][0], total=total_size, of=len(files))
        local_files = [os.path.join(mount, "colabllm_models", fn) for fn, _ in files]
        for idx, ((fn, sz), dest) in enumerate(zip(files, local_files), 1):
            download_file(f"https://huggingface.co/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, sz, hf_token, "download", idx, len(files))
        if not is_runnable_gguf(local_files[0]):
            if more:
                emit("load", detail=f"Self-healing: skipping non-model GGUF {os.path.basename(local_files[0])}, trying next...")
                continue
            fatal(f"{os.path.basename(local_files[0])} is not a runnable LLM GGUF")
        rc, tail, bad_file = start_llama_server(srv, local_files[0], repo, ctx_len, port, total_size, vram_bytes, env)
        if rc == 0:
            return
        if bad_file and more:
            emit("load", detail=f"Self-healing: {os.path.basename(local_files[0])} failed to load, trying next quant...")
            continue
        if tail:
            print("\n".join(tail), flush=True)
        fatal(f"llama-server exited {rc}", rc)

if __name__ == "__main__":
    main()
