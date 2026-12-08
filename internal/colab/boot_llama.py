# boot_llama.py: resolves GGUF weights and launches llama-server on 127.0.0.1.
# Appended after boot_fetch.py by boot.go; uses stdlib + helpers defined there.
PID_FILE = "/tmp/colabgpu_llama.pid"
AUX_SUBS = ("mmproj", "imatrix", "/mtp", "mtp-", "draft", "vocab", "-lora", "_lora", "lora.", "adapter", "cvector", "control-vector", "projector", "/speculative", "speculative-")

def find_llama_bin(bin_root):
    hits = [(r, fn) for r, _, fs in os.walk(bin_root) for fn in fs]
    return next((os.path.join(r, fn) for r, fn in hits if fn in ("llama-server", "llama-server.exe")), None), sorted({r for r, fn in hits if ".so" in fn})

def ensure_llama_server(mount, cache_dir="", gh_base="https://api.github.com"):
    bin_root = os.path.join(mount, "colabgpu_bin")
    srv, libs = find_llama_bin(bin_root)
    if not srv:
        emit("runtime", detail="Checking llama.cpp CUDA 12.8 release...")
        assets = []
        for rel in http_json(f"{gh_base.rstrip('/')}/repos/ggml-org/llama.cpp/releases?per_page=5"):
            hits = [a for a in rel.get("assets", []) if re.match(r"(cudart-)?llama-.*-bin-ubuntu-cuda-12\.8-x64\.tar\.gz$", a["name"])]
            if any(a["name"].startswith("llama-") for a in hits):
                assets = sorted(hits, key=lambda a: a["name"].startswith("llama-")); break
        if not assets:
            fatal("no ubuntu CUDA 12.8 llama.cpp release found")
        os.makedirs(bin_root, exist_ok=True)
        for idx, a in enumerate(assets, 1):
            tgz = os.path.join(bin_root, a["name"])
            digest = a.get("digest", "")
            want_sha = digest.split(":", 1)[1] if digest.startswith("sha256:") else ""
            download_file(a["browser_download_url"], tgz, a["size"], "", "runtime", idx, len(assets), cache_dir, sha256=want_sha)
            emit("runtime", detail=f"Extracting {a['name']}...")
            with tarfile.open(tgz, "r:gz") as tf: tf.extractall(bin_root, **({"filter": "tar"} if hasattr(tarfile, "tar_filter") else {}))
            os.remove(tgz)
        srv, libs = find_llama_bin(bin_root)
        if not srv: fatal("llama-server missing after extraction")
    os.chmod(srv, 0o755)
    return srv, libs

def pick_gguf_candidates(repo, quant_filter, vram_bytes=0, mem_avail=0, free_disk=0, hf_token="", hf_base="https://huggingface.co"):
    meta = http_json(f"{hf_base.rstrip('/')}/api/models/{repo}?blobs=true", hf_token)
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

def supports_flag(srv, env, flag):
    with contextlib.suppress(Exception):
        r = subprocess.run([srv, "--help"], env=env, capture_output=True, text=True, timeout=10)
        return flag in (r.stdout or "") + (r.stderr or "")
    return False

def resolve_mmproj(repo, plan_mmproj, hf_token, hf_base):
    meta = http_json(f"{hf_base.rstrip('/')}/api/models/{repo}?blobs=true", hf_token)
    sibs = {s.get("rfilename", ""): int(s.get("size") or 0) for s in meta.get("siblings", [])}
    if plan_mmproj:
        return plan_mmproj, sibs.get(plan_mmproj, 0), sibs
    hits = [fn for fn, sz in sibs.items() if sz > 0 and "mmproj" in fn.lower() and fn.lower().endswith(".gguf")]
    for pref in ("bf16", "f16", "q8_0"):
        for h in sorted(hits):
            if pref in h.lower(): return h, sibs[h], sibs
    pick = sorted(hits)[0] if hits else ""
    return pick, sibs.get(pick, 0), sibs

def start_llama_server(srv, pid_file, model_path, model_id, ctx_len, port, parallel, total_size, vram_bytes, env, fixed=False, mmproj_path=""):
    emit("load", detail="Loading model weights into GPU...")
    base = [srv, "-m", model_path, "--alias", model_id, "--host", "127.0.0.1", "--port", str(port), "--jinja", "-np", str(max(1, parallel))]
    if mmproj_path:
        base += ["--mmproj", mmproj_path]
    if supports_flag(srv, env, "--cache-reuse"):
        base += ["--cache-reuse", "256"]
    use_f16_kv = vram_bytes > 0 and (vram_bytes - total_size) >= max(8_000_000_000, ctx_len * max(1, parallel) * 200_000)
    kv = ["-fa", "on"] if use_f16_kv else ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"]
    kv_q8 = ["-fa", "on", "-ctk", "q8_0", "-ctv", "q8_0"]
    profiles = (lambda ps: [ps[1]] if fixed else ps)([["-ngl", "999", "-c", "0"] + kv, ["-ngl", "999", "-c", str(ctx_len)] + kv, ["-ngl", "999", "-c", "65536"] + kv_q8, ["-ngl", "999", "-c", "32768"] + kv_q8, ["-ngl", "999", "-c", "8192"]] if vram_bytes > 0 and total_size <= vram_bytes * 0.85 else [["-ngl", "999", "--cpu-moe", "-c", "0"] + kv_q8, ["-ngl", "999", "--cpu-moe", "-c", str(ctx_len)] + kv_q8, ["-ngl", "999", "--cpu-moe", "-c", "65536"] + kv_q8, ["-ngl", "999", "--cpu-moe", "-c", "32768"] + kv_q8, ["-ngl", "999", "--cpu-moe", "-c", "8192"], ["-ngl", "32", "-c", "8192"], ["-ngl", "0", "-c", "4096"]])
    rc, tail, bad_file = 1, collections.deque(maxlen=40), False
    for idx, extra in enumerate(profiles):
        if idx > 0:
            emit("load", detail=f"Retrying lighter GPU offload ({idx+1}/{len(profiles)})...")
        t0, _ = time.monotonic(), tail.clear()
        proc = subprocess.Popen(base + extra, env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
        with contextlib.suppress(OSError):
            pathlib.Path(pid_file).write_text(str(proc.pid))
        for line in proc.stdout:
            tail.append(line.rstrip())
        rc = proc.wait()
        txt = "\n".join(tail).lower()
        bad_file = rc != 0 and (time.monotonic() - t0) < 15 and "unknown model architecture" not in txt and "out of memory" not in txt and "alloc" not in txt and ("key not found in model" in txt or "failed to load model" in txt)
        if rc <= 0 or bad_file or (time.monotonic() - t0) >= 90:
            break
    return rc, tail, bad_file

def boot(plan_json):
    kill_old_boot()
    plan = json.loads(plan_json)
    repo_arg, parallel, port = plan["repo"].strip(), max(1, int(plan.get("parallel") or 1)), int(plan.get("port") or 8000)
    fixed, ctx_len = bool(plan.get("fixed_ctx")), int(plan.get("ctx") or 131072) * max(1, int(plan.get("parallel") or 1))
    hf_base, gh_base = plan.get("hf_base_url") or "https://huggingface.co", plan.get("gh_base_url") or "https://api.github.com"
    repo, quant = (repo_arg.split(":", 1) + [""])[:2]
    hf_token, cache_dir = os.environ.get("HF_TOKEN", "").strip(), detect_cache_root()
    stop_existing_server(port, PID_FILE, "llama-server")
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    models_dir = pathlib.Path(mount, "colabgpu_models")
    if models_dir.is_dir():
        free_disk += sum(f.stat().st_size for f in models_dir.rglob("*.gguf") if f.is_file())
    mm_fn, mm_sz, sibs = resolve_mmproj(repo, plan.get("mmproj") or "", hf_token, hf_base)
    pfiles = [fn for fn in (plan.get("files") or []) if fn in sibs and sibs[fn] > 0]
    cands = [([(fn, sibs[fn]) for fn in pfiles], sum(sibs[fn] for fn in pfiles))] if pfiles else pick_gguf_candidates(repo, quant, vram_bytes, mem_avail, free_disk, hf_token, hf_base)
    mem_lim = max(0, vram_bytes + mem_avail - 2_000_000_000) if mem_avail > 0 else 0
    fit_cands = [(fs, sz) for fs, sz in cands if sz <= free_disk - 2_000_000_000 and (mem_lim <= 0 or sz <= mem_lim)]
    if not fit_cands:
        fatal(f"GGUF size ({cands[0][1]/1e9:.1f} GB) exceeds VM limits ({free_disk/1e9:.1f} GB disk, {mem_lim/1e9:.1f} GB usable mem)")
    srv, libs = ensure_llama_server(mount, cache_dir, gh_base)
    env = {**os.environ, **({"LD_LIBRARY_PATH": ":".join(libs) + (":" + os.environ["LD_LIBRARY_PATH"] if os.environ.get("LD_LIBRARY_PATH") else "")} if libs else {})}
    mm_path = ""
    if mm_fn:
        mm_path = os.path.join(mount, "colabgpu_models", mm_fn)
        download_file(f"{hf_base.rstrip('/')}/{repo}/resolve/main/" + urllib.parse.quote(mm_fn, safe="/"), mm_path, mm_sz, hf_token, "download", 1, 1, cache_dir)
    for cidx, (files, total_size) in enumerate(fit_cands):
        more = not quant and cidx + 1 < len(fit_cands)
        emit("select", file=files[0][0], total=total_size, of=len(files))
        local_files = [os.path.join(mount, "colabgpu_models", fn) for fn, _ in files]
        for idx, ((fn, sz), dest) in enumerate(zip(files, local_files), 1):
            download_file(f"{hf_base.rstrip('/')}/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, sz, hf_token, "download", idx, len(files), cache_dir)
        if not is_runnable_gguf(local_files[0]):
            if more: emit("load", detail=f"Self-healing: skipping non-model GGUF {os.path.basename(local_files[0])}, trying next..."); continue
            fatal(f"{os.path.basename(local_files[0])} is not a runnable LLM GGUF")
        rc, tail, bad_file = start_llama_server(srv, PID_FILE, local_files[0], repo_arg, ctx_len, port, parallel, total_size, vram_bytes, env, fixed, mm_path)
        if rc == 0: return
        if bad_file and more: emit("load", detail=f"Self-healing: {os.path.basename(local_files[0])} failed to load, trying next quant..."); continue
        fatal("llama-server exited " + str(rc) + "\n" + "\n".join(tail), rc)
