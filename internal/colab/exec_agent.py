import codecs, hmac, http.server, json, os, selectors, shutil, signal, subprocess, sys, tarfile, tempfile, threading, time, urllib.parse

PORT, TOKEN = int(sys.argv[1]) if len(sys.argv) > 1 else 8123, os.environ.get("COLABGPU_AGENT_TOKEN") or (sys.argv[2] if len(sys.argv) > 2 else "")
WORK, JOBS, LOCK, MAX_EVENTS, MAX_JOBS = os.environ.get("COLABGPU_WORKDIR", "/content/work"), {}, threading.Lock(), 4096, 32
SIGS = {"INT": signal.SIGINT, "TERM": signal.SIGTERM, "KILL": signal.SIGKILL}
DRIVE_ENV = {"HF_HOME": "/content/drive/MyDrive/colabgpu_cache/hf", "UV_CACHE_DIR": "/content/drive/MyDrive/colabgpu_cache/uv"}

def find_uv():
    return shutil.which("uv") or (p if os.path.isfile(p := os.path.expanduser("~/.local/bin/uv")) else "")
def gpu_stats():
    try:
        p = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.used,memory.total,utilization.gpu", "--format=csv,noheader,nounits"], timeout=2, text=True).splitlines()[0].split(",")
        return {"name": p[0].strip(), "vram_used_mb": int(float(p[1])), "vram_total_mb": int(float(p[2])), "util": int(float(p[3]))}
    except Exception:
        return None
def unpack_tgz(stream, length, root):
    os.makedirs(root, exist_ok=True)
    base, count = os.path.realpath(root), 0
    with tempfile.SpooledTemporaryFile(max_size=16 << 20) as tmp:
        while length > 0 and (chunk := stream.read(min(length, 65536))):
            length -= tmp.write(chunk)
        tmp.seek(0)
        with tarfile.open(fileobj=tmp, mode="r:gz") as tf:
            for m in tf.getmembers():
                rel = os.path.normpath(m.name.lstrip("/\\"))
                dest = os.path.realpath(os.path.join(base, rel))
                if rel in ("", ".") or rel.startswith("..") or os.path.isabs(m.name) or (dest != base and not dest.startswith(base + os.sep)):
                    raise ValueError(f"unsafe path: {m.name}")
                if m.isdir():
                    os.makedirs(dest, exist_ok=True)
                elif m.isreg():
                    os.makedirs(os.path.dirname(dest), exist_ok=True)
                    with tf.extractfile(m) as src, open(dest, "wb") as dst:
                        shutil.copyfileobj(src, dst)
                    if m.mode & 0o111:
                        os.chmod(dest, (m.mode & 0o777) | 0o600)
                    count += 1
                else:
                    raise ValueError(f"unsupported tar entry: {m.name}")
    return count
def pack_tgz(target, since=0.0):
    tmp, is_dir = tempfile.SpooledTemporaryFile(max_size=16 << 20), os.path.isdir(target)
    files = [fp for fp in ([os.path.join(b, fn) for b, _, fs in os.walk(target) for fn in fs] if is_dir else [target]) if since <= 0 or os.path.getmtime(fp) > since]
    with tarfile.open(fileobj=tmp, mode="w:gz") as tf:
        for fp in files:
            tf.add(fp, arcname=os.path.relpath(fp, target) if is_dir else os.path.basename(target))
    size = tmp.seek(0, os.SEEK_END)
    tmp.seek(0)
    return tmp, size, len(files)

class Job:
    def __init__(self, cmd, cwd, env):
        self.cond, self.events, self.seq, self.exit, self.proc = threading.Condition(), [], 0, None, None
        threading.Thread(target=self._run, args=(cmd, cwd, env), daemon=True).start()
    def append(self, obj):
        with self.cond:
            self.seq += 1
            self.events.append((self.seq, obj))
            del self.events[:-MAX_EVENTS]
            self.cond.notify_all()
    def kill(self, sig):
        with self.cond:
            proc = None if self.exit is not None else self.proc
        try:
            return bool(proc) and not os.killpg(proc.pid, SIGS.get((sig or "INT").upper(), signal.SIGINT))
        except (ProcessLookupError, OSError):
            return False
    def _run(self, cmd, cwd, env):
        code, proc = 1, None
        try:
            os.makedirs(cwd, exist_ok=True)
            if ("uv " in cmd or cmd.strip().startswith("uv") or os.path.isfile(os.path.join(cwd, "pyproject.toml"))) and not find_uv():
                self.append({"stream": "stderr", "data": "[colabgpu] installing uv...\n"})
                subprocess.run(["sh", "-c", "curl -LsSf https://astral.sh/uv/install.sh | sh"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
            proc = subprocess.Popen(["bash", "-c", cmd], cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
            with self.cond:
                self.proc = proc
            with selectors.DefaultSelector() as sel:
                for name, pipe in (("stdout", proc.stdout), ("stderr", proc.stderr)):
                    sel.register(pipe, selectors.EVENT_READ, (name, codecs.getincrementaldecoder("utf-8")("replace")))
                while sel.get_map():
                    for key, _ in sel.select(timeout=1.0):
                        chunk, (name, dec) = os.read(key.fd, 8192), key.data
                        if text := (dec.decode(chunk, False) if chunk else dec.decode(b"", True)):
                            self.append({"stream": name, "data": text})
                        if not chunk:
                            sel.unregister(key.fileobj)
                            key.fileobj.close()
            code = proc.wait()
        except Exception as exc:
            self.append({"stream": "stderr", "data": f"[colabgpu] exec error: {exc}\n"})
        finally:
            if proc:
                proc.stdout.close()
                proc.stderr.close()
                if proc.poll() is None:
                    proc.kill()
                    proc.wait()
            with self.cond:
                self.proc, self.exit = None, code
                self.cond.notify_all()

class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *args): pass
    def _head(self, code, **hdrs):
        self.send_response(code)
        for k, v in hdrs.items():
            self.send_header(k.replace("_", "-"), str(v))
        self.end_headers()
    def _json(self, code, obj):
        body = json.dumps(obj).encode()
        self._head(code, Content_Type="application/json", Content_Length=len(body))
        self.wfile.write(body)
    def _emit(self, obj):
        self.wfile.write((json.dumps(obj) + "\n").encode())
        self.wfile.flush()
        return time.monotonic()
    def _route(self, *paths):
        if not TOKEN or not hmac.compare_digest(self.headers.get("X-Colabgpu-Token", ""), TOKEN):
            return self._json(401, {"error": "unauthorized"})
        u = urllib.parse.urlsplit(self.path)
        if u.path not in paths:
            return self._json(404, {"error": "not found"})
        self.qs = {k: v[0] for k, v in urllib.parse.parse_qs(u.query).items()}
        return u.path
    def _stream_job(self, job, after):
        self._head(200, Content_Type="application/x-ndjson", Cache_Control="no-cache", X_Accel_Buffering="no", Connection="close")
        cursor, last_gpu, last_emit = max(0, after), 0.0, time.monotonic()
        try:
            while True:
                with job.cond:
                    if cursor >= job.seq and job.exit is None:
                        job.cond.wait(timeout=3.0)
                    batch, code, end_seq = [(s, ev) for s, ev in job.events if s > cursor], job.exit, job.seq
                for s, ev in batch:
                    cursor, last_emit = s, self._emit({**ev, "seq": s})
                if code is not None and cursor >= end_seq:
                    return self._emit({"exit": code})
                now = time.monotonic()
                if now - last_gpu >= 3.0 and (last_gpu := now) and (g := gpu_stats()):
                    last_emit = self._emit({"gpu": g})
                elif now - last_emit >= 15.0:
                    last_emit = self._emit({"ping": 1})
        except OSError:
            return
    def do_GET(self):
        if not (path := self._route("/health", "/attach", "/pull")):
            return
        if path == "/health":
            return self._json(200, {"ok": True, "uv": bool(find_uv()), "drive": os.path.isdir("/content/drive/MyDrive"), "cwd": WORK})
        if path == "/attach":
            with LOCK:
                job = JOBS.get(self.qs.get("id", ""))
            return self._stream_job(job, int(self.qs.get("after") or 0)) if job else self._json(404, {"error": "job not found"})
        p, since = self.qs.get("path", ""), float(self.qs.get("since") or 0)
        target = p if os.path.isabs(p) else os.path.join(WORK, p)
        if not p or not os.path.exists(target):
            return self._json(404, {"error": f"not found: {target}"})
        snap, (tmp, size, count) = time.time(), pack_tgz(target, since)
        with tmp:
            empty = since > 0 and count == 0
            self._head(204 if empty else 200, Content_Type="application/gzip", Content_Length=0 if empty else size, X_Colabgpu_Now=f"{snap:.3f}")
            if not empty:
                shutil.copyfileobj(tmp, self.wfile)
    def do_PUT(self):
        if self._route("/sync"):
            root = self.qs.get("dir") or WORK
            try:
                self._json(200, {"ok": True, "files": unpack_tgz(self.rfile, int(self.headers.get("Content-Length", "0")), root), "dir": root})
            except Exception as exc:
                self._json(400, {"error": str(exc)})
    def do_POST(self):
        if not (path := self._route("/kill", "/exec")):
            return
        if path == "/kill":
            with LOCK:
                job = JOBS.get(self.qs.get("id", ""))
            return self._json(200, {"ok": True}) if (job and job.kill(self.qs.get("sig"))) else self._json(404, {"error": "not running"})
        spec = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))).decode() or "{}")
        cwd, cmd, jid = (spec.get("cwd") or WORK).strip() or WORK, spec.get("cmd", ""), spec.get("id") or "default"
        env = {**(DRIVE_ENV if os.path.isdir("/content/drive/MyDrive") else {}), **os.environ, "PATH": f"{os.path.expanduser('~/.local/bin')}:{os.environ.get('PATH', '')}", "PYTHONUNBUFFERED": "1", **{str(k): str(v) for k, v in (spec.get("env") or {}).items()}}
        with LOCK:
            if not (job := JOBS.get(jid)):
                for k in [k for k, j in JOBS.items() if j.exit is not None][:max(0, len(JOBS) - MAX_JOBS + 1)]:
                    JOBS.pop(k, None)
                job = JOBS[jid] = Job(cmd, cwd, env)
        self._stream_job(job, 0)

if __name__ == "__main__":
    os.makedirs(WORK, exist_ok=True)
    http.server.ThreadingHTTPServer(("127.0.0.1", PORT), Handler).serve_forever()
