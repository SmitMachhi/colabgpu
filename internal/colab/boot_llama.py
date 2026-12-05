import collections
import json
import os
import re
import shutil
import subprocess
import sys
import tarfile
import time
import urllib.error
import urllib.parse
import urllib.request

if hasattr(sys.stdout, "reconfigure"):
    sys.stdout.reconfigure(line_buffering=True)

def log(msg):
    print(f"[colabllm] {msg}", flush=True)

def http_json(url, token=""):
    hdrs = {"User-Agent": "colabllm"}
    if token:
        hdrs["Authorization"] = f"Bearer {token}"
    req = urllib.request.Request(url, headers=hdrs)
    try:
        with urllib.request.urlopen(req, timeout=30) as r:
            return json.loads(r.read().decode("utf-8"))
    except urllib.error.HTTPError as e:
        if e.code in (401, 403):
            print(f"COLABLLM_FATAL: Hugging Face HTTP {e.code} for {url} (gated/private repo — accept terms on Hugging Face and set HF_TOKEN)", flush=True)
        else:
            print(f"COLABLLM_FATAL: HTTP {e.code} for {url}", flush=True)
        sys.exit(2)

def download_file(url, dest, token=""):
    os.makedirs(os.path.dirname(dest), exist_ok=True)
    auth_hdr = f"Authorization: Bearer {token}"
    if shutil.which("aria2c"):
        cmd = ["aria2c", "-x", "16", "-s", "16", "-k", "16M", "--file-allocation=none", "--allow-overwrite=true", "--console-log-level=error", "--summary-interval=15", "-d", os.path.dirname(dest), "-o", os.path.basename(dest)]
        if token:
            cmd.append(f"--header={auth_hdr}")
        if subprocess.call(cmd + [url]) == 0:
            return
    cmd = ["curl", "-fL", "-C", "-", "-o", dest] + (["-H", auth_hdr] if token else []) + [url]
    rc = subprocess.call(cmd)
    if rc != 0:
        hint = " (gated/private repo — check HF_TOKEN and license access)" if rc == 22 else ""
        print(f"COLABLLM_FATAL: download failed ({rc}) for {url}{hint}", flush=True)
        sys.exit(rc)

def detect_hardware():
    vram_bytes, gpu_name = 0, "CPU"
    try:
        out = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.total", "--format=csv,noheader,nounits"], text=True).strip()
        if out:
            parts = out.splitlines()[0].split(",")
            gpu_name = parts[0].strip()
            vram_bytes = int(float(parts[1].strip())) * 1024 * 1024
    except Exception:
        pass
    mem_avail = 0
    try:
        with open("/proc/meminfo") as f:
            for line in f:
                if line.startswith("MemAvailable:"):
                    mem_avail = int(line.split()[1]) * 1024
    except Exception:
        pass
    mounts = [p for p in ("/content", "/tmp", "/root") if os.path.isdir(p)]
    best_mount = max(mounts, key=lambda p: shutil.disk_usage(p).free)
    free_disk = shutil.disk_usage(best_mount).free
    log(f"GPU={gpu_name} VRAM={vram_bytes/1e9:.1f}GB RAM_AVAIL={mem_avail/1e9:.1f}GB MOUNT={best_mount} FREE_DISK={free_disk/1e9:.1f}GB")
    return vram_bytes, mem_avail, best_mount, free_disk

def ensure_llama_server(mount):
    bin_root = os.path.join(mount, "colabllm_bin")
    def find_bin():
        libs = set()
        srv = None
        for r, _, files in os.walk(bin_root):
            for fn in files:
                fp = os.path.join(r, fn)
                if fn == "llama-server":
                    srv = fp
                if ".so" in fn:
                    libs.add(r)
        return srv, sorted(libs)
    srv, libs = find_bin()
    if not srv:
        log("Fetching latest ggml-org/llama.cpp CUDA 12.8 release...")
        rels = http_json("https://api.github.com/repos/ggml-org/llama.cpp/releases?per_page=5")
        assets = []
        for rel in rels:
            llama_tgz = next((a for a in rel.get("assets", []) if re.match(r"llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])), None)
            cudart_tgz = next((a for a in rel.get("assets", []) if re.match(r"cudart-llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])), None)
            if llama_tgz:
                assets = [a for a in (cudart_tgz, llama_tgz) if a]
                break
        if not assets:
            print("COLABLLM_FATAL: no ubuntu CUDA 12.8 llama.cpp release asset found", flush=True)
            sys.exit(2)
        os.makedirs(bin_root, exist_ok=True)
        for a in assets:
            tgz = os.path.join(bin_root, a["name"])
            log(f"Downloading {a['name']} ({a['size']/1e6:.0f} MB)...")
            download_file(a["browser_download_url"], tgz)
            with tarfile.open(tgz, "r:gz") as tf:
                tf.extractall(bin_root)
            os.remove(tgz)
        srv, libs = find_bin()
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
        key = re.sub(r"-\d{5}-of-\d{5}\.gguf$", "", fn, flags=re.I)
        groups[key].append((fn, sz))
    if not groups:
        print(f"COLABLLM_FATAL: no matching GGUF files in {repo}", flush=True)
        sys.exit(2)
    if not quant_filter and len(groups) > 1:
        q4 = {k: v for k, v in groups.items() if "q4" in k.lower()}
        if q4:
            groups = q4
    best_key = min(groups.keys(), key=lambda k: sum(x[1] for x in groups[k]))
    files = sorted(groups[best_key])
    return files, sum(x[1] for x in files)

def main():
    repo_arg, ctx_len, port = sys.argv[1], int(sys.argv[2]), int(sys.argv[3])
    repo, quant = (repo_arg.split(":", 1) + [""])[:2]
    hf_token = os.environ.get("HF_TOKEN", "").strip()
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    files, total_size = pick_gguf_group(repo, quant, hf_token)
    log(f"Selected {len(files)} file(s), total {total_size/1e9:.1f} GB: {files[0][0]}")
    if total_size > free_disk - 2_000_000_000:
        print(f"COLABLLM_FATAL: GGUF size ({total_size/1e9:.1f} GB) exceeds VM free disk ({free_disk/1e9:.1f} GB)", flush=True)
        sys.exit(2)
    if mem_avail > 0 and total_size > vram_bytes + mem_avail:
        print(f"COLABLLM_FATAL: GGUF size ({total_size/1e9:.1f} GB) exceeds GPU VRAM ({vram_bytes/1e9:.1f} GB) + VM RAM ({mem_avail/1e9:.1f} GB) — pick a smaller quant or larger GPU", flush=True)
        sys.exit(2)
    subprocess.call(["sh", "-c", "command -v aria2c >/dev/null || (apt-get update -qq && apt-get install -y -qq aria2 >/dev/null 2>&1 || true)"])
    srv, libs = ensure_llama_server(mount)
    local_files = []
    for fn, sz in files:
        dest = os.path.join(mount, "colabllm_models", fn)
        local_files.append(dest)
        if os.path.isfile(dest) and os.path.getsize(dest) == sz:
            log(f"Cached {fn} ({sz/1e9:.1f} GB)")
            continue
        log(f"Downloading {fn} ({sz/1e9:.1f} GB)...")
        download_file(f"https://huggingface.co/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, hf_token)
    env = os.environ.copy()
    if libs:
        env["LD_LIBRARY_PATH"] = ":".join(libs) + (":" + env["LD_LIBRARY_PATH"] if env.get("LD_LIBRARY_PATH") else "")
    base = [srv, "-m", local_files[0], "--alias", repo, "--host", "127.0.0.1", "--port", str(port), "--jinja"]
    if vram_bytes > 0 and total_size <= vram_bytes * 0.85:
        profiles = [["-ngl", "999", "-c", str(ctx_len)]]
    else:
        profiles = [
            ["-ngl", "999", "--cpu-moe", "-c", "8192"],
            ["-ngl", "20", "--cpu-moe", "-c", "4096"],
            ["-ngl", "0", "-c", "4096"],
        ]
    rc = 1
    tail = collections.deque(maxlen=40)
    for idx, extra in enumerate(profiles):
        cmd = base + extra
        log(f"Starting llama-server ({idx+1}/{len(profiles)}): " + " ".join(cmd))
        t0 = time.monotonic()
        tail.clear()
        proc = subprocess.Popen(cmd, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
        for line in proc.stdout:
            tail.append(line.rstrip())
            if len(tail) <= 20 or "listening" in line.lower() or "error" in line.lower():
                print(line, end="", flush=True)
        rc = proc.wait()
        if rc == 0 or (time.monotonic() - t0) >= 90 or idx == len(profiles) - 1:
            break
        log(f"llama-server exited {rc} quickly; retrying lighter GPU offload...")
    if rc != 0:
        for t in tail:
            print(t, flush=True)
        print(f"COLABLLM_FATAL: llama-server exited with code {rc}", flush=True)
        sys.exit(rc)

if __name__ == "__main__":
    main()
