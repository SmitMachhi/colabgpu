# boot_ninfer.py: fetches verified ninfer-serve + .ninfer* bundle and serves on 127.0.0.1.
# Appended after boot_fetch.py by boot.go; requires NVIDIA Blackwell (G4 / sm_120a) on Linux.
import ctypes

PID_FILE = "/tmp/colabgpu_ninfer.pid"
NINFER_RELEASES_PATH = "/repos/SmitMachhi/colabgpu/releases?per_page=100"

def check_io_uring():
    if os.name != "posix" or getattr(os.uname(), "sysname", "") != "Linux":
        return
    blocked = False
    with contextlib.suppress(Exception):
        libc = ctypes.CDLL(None, use_errno=True)
        blocked = libc.syscall(425, 8, 0) == -1 and ctypes.get_errno() in (1, 38)
    if blocked:
        fatal("Colab sandbox blocks io_uring (EPERM/ENOSYS); use the GGUF build instead")

def find_ninfer_bin(bin_root):
    hits = [(r, fn) for r, _, fs in os.walk(bin_root) for fn in fs]
    return next((os.path.join(r, fn) for r, fn in hits if fn in ("ninfer-serve", "ninfer-serve.exe")), None), sorted({r for r, fn in hits if ".so" in fn})

def parse_sha256_text(url, asset_name):
    try:
        with urllib.request.urlopen(urllib.request.Request(url, headers={"User-Agent": "colabgpu"}), timeout=20) as r:
            for line in r.read().decode("utf-8", "replace").splitlines():
                parts = line.strip().split()
                if len(parts) >= 2 and len(parts[0]) == 64 and parts[-1].lstrip("*") == asset_name:
                    h = parts[0].lower()
                    if all(c in "0123456789abcdef" for c in h):
                        return h
    except Exception:
        return ""
    return ""

def ensure_ninfer_serve(mount, plan, cache_dir="", gh_base="https://api.github.com"):
    bin_root = os.path.join(mount, "colabgpu_ninfer_bin")
    srv, libs = find_ninfer_bin(bin_root)
    if not srv:
        url, sha, sz = plan.get("bin_url") or "", plan.get("bin_sha256") or "", 0
        if not url:
            emit("runtime", detail="Checking prebuilt NInfer Blackwell binary...")
            for rel in http_json(f"{gh_base.rstrip('/')}{NINFER_RELEASES_PATH}"):
                if not str(rel.get("tag_name", "")).startswith("ninfer-v"):
                    continue
                assets = rel.get("assets", [])
                tar = next((a for a in assets if "ninfer-serve-linux-x64" in a.get("name", "") and a["name"].endswith(".tar.gz")), None)
                sums = next((a for a in assets if a.get("name") == "SHA256SUMS.txt"), None)
                if tar:
                    url, sz = tar["browser_download_url"], int(tar.get("size") or 0)
                    digest = tar.get("digest", "")
                    sha = sha or (digest.split(":", 1)[1] if digest.startswith("sha256:") else "")
                    if not sha and sums:
                        sha = parse_sha256_text(sums["browser_download_url"], tar.get("name", ""))
                    break
        if not url:
            fatal("no prebuilt NInfer release found; trigger build-ninfer.yml or use the GGUF build")
        sha = sha.strip().lower()
        if len(sha) != 64 or not all(c in "0123456789abcdef" for c in sha):
            fatal("no SHA-256 for ninfer-serve binary; refusing unverified download")
        os.makedirs(bin_root, exist_ok=True)
        tgz = os.path.join(bin_root, "ninfer-serve.tar.gz")
        download_file(url, tgz, sz, "", "runtime", 1, 1, cache_dir, sha256=sha)
        emit("runtime", detail="Extracting ninfer-serve...")
        with tarfile.open(tgz, "r:gz") as tf: tf.extractall(bin_root, **({"filter": "tar"} if hasattr(tarfile, "tar_filter") else {}))
        os.remove(tgz)
        srv, libs = find_ninfer_bin(bin_root)
        if not srv:
            fatal("ninfer-serve missing after extraction")
    os.chmod(srv, 0o755)
    return srv, libs

def write_ninfer_toml(path, model_path, plan):
    vision = "true" if plan.get("vision") else "false"
    lines = [
        "[server]",
        'host = "127.0.0.1"',
        f'port = {int(plan.get("port") or 8000)}',
        f'model_id = {json.dumps(plan.get("model_id") or plan["repo"], ensure_ascii=False)}',
        "",
        "[model]",
        f'path = {json.dumps(model_path, ensure_ascii=False)}',
        f'max_context = {int(plan.get("ctx") or 262144)}',
        f'max_concurrency = {int(plan.get("parallel") or 12)}',
        'context_capacity = "auto"',
        'kv_dtype = "nvfp4"',
        'swa_kv_dtype = "fp8"',
        'linear_state_dtype = "fp32"',
        'ple_placement = "auto"',
        "prefix_reuse = true",
        f"vision = {vision}",
    ]
    if spec := (plan.get("spec") or "").strip():
        lines += [f"spec = {json.dumps(spec, ensure_ascii=False)}", f'proposal_head = "optimized"']
        if dt := int(plan.get("draft_tokens") or 0):
            lines.append(f"draft_tokens = {dt}")
    pathlib.Path(path).write_text("\n".join(lines) + "\n", encoding="utf-8")

def boot(plan_json):
    kill_old_boot()
    plan = json.loads(plan_json)
    repo, port = plan["repo"].strip(), int(plan.get("port") or 8000)
    hf_base, gh_base = plan.get("hf_base_url") or "https://huggingface.co", plan.get("gh_base_url") or "https://api.github.com"
    hf_token, cache_dir = os.environ.get("HF_TOKEN", "").strip(), detect_cache_root()
    stop_existing_server(port, PID_FILE, "ninfer-serve")
    vram_bytes, mem_avail, mount, free_disk = detect_hardware()
    check_io_uring()
    meta = http_json(f"{hf_base.rstrip('/')}/api/models/{repo}?blobs=true", hf_token)
    sibs = {s.get("rfilename", ""): int(s.get("size") or 0) for s in meta.get("siblings", [])}
    want = list(plan.get("files") or [])
    missing = [fn for fn in want if sibs.get(fn, 0) <= 0]
    if missing:
        fatal(f"missing .ninfer files in {repo}: {', '.join(missing)}")
    files = [(fn, sibs[fn]) for fn in want]
    if not files:
        fatal(f"no .ninfer files found in {repo}")
    local_files = [os.path.join(mount, "colabgpu_models", fn) for fn, _ in files]
    free_disk += sum(os.path.getsize(p) for p in local_files if os.path.isfile(p))
    total_size = sum(sz for _, sz in files)
    if total_size > free_disk - 2_000_000_000:
        fatal(f"NInfer artifact ({total_size/1e9:.1f} GB) exceeds free disk ({free_disk/1e9:.1f} GB)")
    srv, libs = ensure_ninfer_serve(mount, plan, cache_dir, gh_base)
    env = {**os.environ, **({"LD_LIBRARY_PATH": ":".join(libs) + (":" + os.environ["LD_LIBRARY_PATH"] if os.environ.get("LD_LIBRARY_PATH") else "")} if libs else {})}
    emit("select", file=files[0][0], total=total_size, of=len(files))
    for idx, ((fn, sz), dest) in enumerate(zip(files, local_files), 1):
        download_file(f"{hf_base.rstrip('/')}/{repo}/resolve/main/" + urllib.parse.quote(fn, safe="/"), dest, sz, hf_token, "download", idx, len(files), cache_dir)
    toml_path = os.path.join(mount, "colabgpu_ninfer_bin", "ninfer.toml")
    write_ninfer_toml(toml_path, local_files[0], plan)
    emit("load", detail="Loading NInfer weights into Blackwell VRAM...")
    proc = subprocess.Popen([srv, "--config", toml_path], env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, errors="replace")
    with contextlib.suppress(OSError): pathlib.Path(PID_FILE).write_text(str(proc.pid))
    tail = collections.deque(maxlen=40)
    for line in proc.stdout: tail.append(line.rstrip())
    rc = proc.wait()
    if rc != 0 and rc != -signal.SIGTERM:
        fatal(f"ninfer-serve exited {rc}\n" + "\n".join(tail), abs(rc) or 1)
