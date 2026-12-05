import collections, json, os, re, shutil, subprocess, sys, tarfile, threading, time
import urllib.error, urllib.parse, urllib.request

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(line_buffering=True)

def emit(stage, **kw):
    print("[colabllm:progress] " + json.dumps({"stage": stage, **kw}), flush=True)

def http_json(url, token=""):
    hdrs = {"User-Agent": "colabllm", **({"Authorization": f"Bearer {token}"} if token else {})}
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers=hdrs), timeout=30) as r:
            return json.loads(r.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        msg = " (gated/private repo — accept terms & set HF_TOKEN)" if e.code in (401, 403) else ""
        print(f"COLABLLM_FATAL: HTTP {e.code} for {url}{msg}", flush=True)
        sys.exit(2)

def download_file(url, dest, expected_bytes=0, token="", stage="download", idx=1, of=1):
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    name, auth_hdr, stop = os.path.basename(dest), f"Authorization: Bearer {token}", threading.Event()
    def poll():
        last_b, last_t = 0, time.monotonic()
        while not stop.wait(1.0):
            try:
                st = os.stat(dest)
                done = st.st_blocks * 512 if st.st_blocks > 0 else st.st_size
                done = min(expected_bytes, done) if expected_bytes > 0 else done
            except FileNotFoundError:
                done = 0
            now = time.monotonic()
            bps = max(0, int((done - last_b) / max(0.2, now - last_t)))
            last_b, last_t = done, now
            emit(stage, file=name, done=done, total=expected_bytes, bps=bps, idx=idx, of=of)
    t = threading.Thread(target=poll, daemon=True)
    t.start()
    try:
        if shutil.which("aria2c"):
            cmd = ["aria2c", "-x", "16", "-s", "16", "-k", "16M", "--file-allocation=none", "--allow-overwrite=true", "--console-log-level=error", "--summary-interval=0", "-d", os.path.dirname(dest), "-o", name]
            if token:
                cmd.append(f"--header={auth_hdr}")
            if subprocess.call(cmd + [url]) == 0:
                emit(stage, file=name, done=expected_bytes, total=expected_bytes, bps=0, idx=idx, of=of)
                return
        cmd = ["curl", "-fsSL", "-C", "-", "-o", dest] + (["-H", auth_hdr] if token else []) + [url]
        rc = subprocess.call(cmd)
        if rc != 0:
            hint = " (gated/private repo — check HF_TOKEN)" if rc == 22 else ""
            print(f"COLABLLM_FATAL: download failed ({rc}) for {url}{hint}", flush=True)
            sys.exit(rc)
        emit(stage, file=name, done=expected_bytes, total=expected_bytes, bps=0, idx=idx, of=of)
    finally:
        stop.set()

def detect_hardware():
    vram_bytes, gpu_name, mem_avail = 0, "CPU", 0
    try:
        out = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"], text=True).strip()
        if out:
            p = out.splitlines()[0].split(",")
            gpu_name, vram_bytes = p[0].strip(), int(float(p[1].strip())) * 1024 * 1024
    except Exception:
        pass
    try:
        with open("/proc/meminfo") as f:
            mem_avail = next((int(l.split()[1]) * 1024 for l in f if l.startswith("MemAvailable:")), 0)
    except Exception:
        pass
    mounts = [p for p in ("/content", "/tmp", "/root") if os.path.isdir(p)]
    best_mount = max(mounts, key=lambda p: shutil.disk_usage(p).free)
    free_disk = shutil.disk_usage(best_mount).free
    emit("hardware", gpu=gpu_name, vram_gb=round(vram_bytes/1e9, 1), ram_gb=round(mem_avail/1e9, 1), disk_gb=round(free_disk/1e9, 1))
    return vram_bytes, mem_avail, best_mount, free_disk

def find_llama_bin(bin_root):
    srv, libs = None, set()
    for r, _, files in os.walk(bin_root):
        for fn in files:
            if fn == "llama-server":
                srv = os.path.join(r, fn)
            if ".so" in fn:
                libs.add(r)
    return srv, sorted(libs)

def ensure_llama_server(mount):
    bin_root = os.path.join(mount, "colabllm_bin")
    srv, libs = find_llama_bin(bin_root)
    if not srv:
        emit("runtime", detail="Checking llama.cpp CUDA 12.8 release...")
        assets = []
        for rel in http_json("https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=5"):
            lt = next((a for a in rel.get("assets", []) if re.match(r"llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])), None)
            ct = next((a for a in rel.get("assets", []) if re.match(r"cudart-llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])), None)
            if lt:
                assets = [a for a in (ct, lt) if a]
                break
        if not assets:
            print("COLABLLM_FATAL: no ubuntu CUDA 12.8 llama.cpp release found", flush=True)
            sys.exit(2)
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
        print("COLABLLM_FATAL: llama-server missing after extraction", flush=True)
        sys.exit(2)
    os.chmod(srv, 0o755)
    return srv, libs

def pick_gguf_group(repo, quant_filter, hf_token=""):
    meta = http_json(f"https://huggingface.co/api/models/{repo}?blobs=true", hf_token)
    groups = collections.defaultdict(list)
    for s in meta.get("siblings", []):
        fn, sz = s.get("rfilename", ""), int(s.get("size") or 0)
        low = fn.lower()
        if not low.endswith(".gguf") or sz <= 0 or any(x in low for x in ("mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab")):
            continue
        if quant_filter and quant_filter.lower() not in low:
            continue
        groups[re.sub(r"-\d{5}-of-\d{5}\.gguf$", "", fn, flags=re.I)].append((fn, sz))
    if not groups:
        print(f"COLABLLM_FATAL: no matching GGUF files in {repo}", flush=True)
        sys.exit(2)
    if not quant_filter and len(groups) > 1:
        q4 = {k: v for k, v in groups.items() if "q4" in k.lower()}
        groups = q4 or groups
    best = min(groups.keys(), key=lambda k: sum(x[1] for x in groups[k]))
    files = sorted(groups[best])
    return files, sum(x[1] for x in files)

def main():
    repo_arg, ctx_len, port = sys.argv[1].strip().strip("'\""), int(sys.argv[2]), int(sys.argv[3])
    repo, quant = (repo_arg.split(":", 1) + [""])[:2]
    hf_token = os.environ.get("HF_TOKEN", "").strip()
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    files, total_size = pick_gguf_group(repo, quant, hf_token)
    emit("select", file=files[0][0], total=total_size, of=len(files))
    if total_size > free_disk - 2_000_000_000:
        print(f"COLABLLM_FATAL: GGUF size ({total_size/1e9:.1f} GB) exceeds VM disk ({free_disk/1e9:.1f} GB)", flush=True)
        sys.exit(2)
    if mem_avail > 0 and total_size > vram_bytes + mem_avail:
        print(f"COLABLLM_FATAL: GGUF size ({total_size/1e9:.1f} GB) exceeds VRAM ({vram_bytes/1e9:.1f} GB) + RAM ({mem_avail/1e9:.1f} GB)", flush=True)
        sys.exit(2)
    subprocess.call(["sh", "-c", "command -v aria2c >/dev/null || (apt-get update -qq && apt-get install -y -qq aria2 >/dev/null 2>&1 || true)"])
    srv, libs = ensure_llama_server(mount)
    local_files = []
    for idx, (fn, sz) in enumerate(files, 1):
        dest = os.path.join(mount, "colabllm_models", fn)
        local_files.append(dest)
        if os.path.isfile(dest) and os.path.getsize(dest) == sz:
            emit("download", file=os.path.basename(fn), done=sz, total=sz, idx=idx, of=len(files))
            continue
        download_file(f"https://huggingface.co/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, sz, hf_token, "download", idx, len(files))
    env = os.environ.copy()
    if libs:
        env["LD_LIBRARY_PATH"] = ":".join(libs) + (":" + env["LD_LIBRARY_PATH"] if env.get("LD_LIBRARY_PATH") else "")
    emit("load", detail="Loading model weights into GPU...")
    base = [srv, "-m", local_files[0], "--alias", repo, "--host", "127.0.0.1", "--port", str(port), "--jinja"]
    profiles = [["-ngl", "999", "-c", str(ctx_len)], ["-ngl", "999", "-c", "8192"], ["-ngl", "999", "-c", "4096"]] if vram_bytes > 0 and total_size <= vram_bytes * 0.85 else [["-ngl", "999", "--cpu-moe", "-c", "8192"], ["-ngl", "32", "-c", "4096"], ["-ngl", "0", "-c", "4096"]]
    rc, tail = 1, collections.deque(maxlen=40)
    for idx, extra in enumerate(profiles):
        if idx > 0:
            emit("load", detail=f"Retrying lighter GPU offload ({idx+1}/{len(profiles)})...")
        t0 = time.monotonic()
        tail.clear()
        proc = subprocess.Popen(base + extra, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
        for line in proc.stdout:
            tail.append(line.rstrip())
        rc = proc.wait()
        if rc == 0 or (time.monotonic() - t0) >= 90 or idx == len(profiles) - 1:
            break
    if rc != 0:
        for t in tail:
            print(t, flush=True)
        print(f"COLABLLM_FATAL: llama-server exited {rc}", flush=True)
        sys.exit(rc)

if __name__ == "__main__":
    main()
