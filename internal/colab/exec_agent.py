import codecs, hmac, http.server, json, os, selectors, shutil, signal, socketserver, subprocess, sys, tarfile, tempfile, threading, time, urllib.parse

PORT, TOKEN = int(sys.argv[1]) if len(sys.argv) > 1 else 8123, os.environ.get("COLABGPU_AGENT_TOKEN") or (sys.argv[2] if len(sys.argv) > 2 else "")
WORK, JOBS, LOCK, MAX_EVENTS, MAX_JOBS = os.environ.get("COLABGPU_WORKDIR", "/content/work"), {}, threading.Lock(), 4096, 32
SIGS = {"INT": signal.SIGINT, "TERM": signal.SIGTERM, "KILL": signal.SIGKILL}

def find_uv():
    p = os.path.expanduser("~/.local/bin/uv")
    return shutil.which("uv") or (p if os.path.isfile(p) else "")
def gpu_stats():
    try:
        p = [x.strip() for x in subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.used,memory.total,utilization.gpu", "--format=csv,noheader,nounits"], timeout=2, text=True).splitlines()[0].split(",")]
        return {"name": p[0], "vram_used_mb": int(float(p[1])), "vram_total_mb": int(float(p[2])), "util": int(float(p[3]))}
    except Exception:
        return None
def safe_join(root, name):
    rel = os.path.normpath(name.lstrip("/\\"))
    if rel in ("", ".") or rel.startswith("..") or os.path.isabs(name):
        raise ValueError(f"unsafe path: {name}")
    dest, base = os.path.realpath(os.path.join(root, rel)), os.path.realpath(root)
    if dest != base and not dest.startswith(base + os.sep):
        raise ValueError(f"path escapes root: {name}")
    return dest
def unpack_tgz(stream, length, root):
    os.makedirs(root, exist_ok=True)
    count = 0
    with tempfile.SpooledTemporaryFile(max_size=16 << 20) as tmp:
        while length > 0 and (chunk := stream.read(min(length, 65536))):
            tmp.write(chunk)
            length -= len(chunk)
        tmp.seek(0)
        with tarfile.open(fileobj=tmp, mode="r:gz") as tf:
            for m in tf.getmembers():
                dest = safe_join(root, m.name)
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
    tmp, count = tempfile.SpooledTemporaryFile(max_size=16 << 20), 0
    with tarfile.open(fileobj=tmp, mode="w:gz") as tf:
        for fp in ([os.path.join(b, fn) for b, _, fs in os.walk(target) for fn in fs] if os.path.isdir(target) else [target]):
            if since <= 0 or os.path.getmtime(fp) > since:
                tf.add(fp, arcname=os.path.relpath(fp, target) if os.path.isdir(target) else os.path.basename(target))
                count += 1
    size = tmp.seek(0, os.SEEK_END)
    tmp.seek(0)
    return tmp, size, count
def build_env(spec):
    env = os.environ.copy()
    env.update({"PATH": f"{os.path.expanduser('~/.local/bin')}:{env.get('PATH', '')}", "PYTHONUNBUFFERED": "1"})
    env.update({str(k): str(v) for k, v in (spec.get("env") or {}).items()})
    if os.path.isdir("/content/drive/MyDrive"):
        env.setdefault("HF_HOME", "/content/drive/MyDrive/colabgpu_cache/hf")
        env.setdefault("UV_CACHE_DIR", "/content/drive/MyDrive/colabgpu_cache/uv")
    return env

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
    def _run(self, cmd, cwd, env):
        if ("uv " in cmd or cmd.strip().startswith("uv") or os.path.isfile(os.path.join(cwd, "pyproject.toml"))) and not find_uv():
            self.append({"stream": "stderr", "data": "[colabgpu] installing uv...\n"})
            subprocess.run(["sh", "-c", "curl -LsSf https://astral.sh/uv/install.sh | sh"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        proc = subprocess.Popen(["bash", "-c", cmd], cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        with self.cond:
            self.proc = proc
        sel = selectors.DefaultSelector()
        dec = {proc.stdout.fileno(): ("stdout", codecs.getincrementaldecoder("utf-8")("replace")),
               proc.stderr.fileno(): ("stderr", codecs.getincrementaldecoder("utf-8")("replace"))}
        for fd in dec:
            sel.register(fd, selectors.EVENT_READ)
        try:
            while sel.get_map():
                for key, _ in sel.select(timeout=1.0):
                    chunk, (name, d) = os.read(key.fd, 8192), dec[key.fd]
                    if text := (d.decode(chunk, False) if chunk else d.decode(b"", True)):
                        self.append({"stream": name, "data": text})
                    if not chunk:
                        sel.unregister(key.fd)
                        os.close(key.fd)
            code = proc.wait()
        finally:
            sel.close()
        with self.cond:
            self.exit = code
            self.cond.notify_all()

class Handler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    def log_message(self, *args): pass
    def _json(self, code, obj):
        body = json.dumps(obj).encode()
        self.send_response(code)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)
    def _emit(self, obj):
        self.wfile.write((json.dumps(obj) + "\n").encode())
        self.wfile.flush()
    def _stream_job(self, job, after):
        self.send_response(200)
        for k, v in (("Content-Type", "application/x-ndjson"), ("Cache-Control", "no-cache"), ("X-Accel-Buffering", "no"), ("Connection", "close")):
            self.send_header(k, v)
        self.end_headers()
        cursor, last_gpu, last_emit = after, 0.0, time.monotonic()
        try:
            while True:
                with job.cond:
                    batch, code, end_seq = [(s, ev) for s, ev in job.events if s > cursor], job.exit, job.seq
                    if not batch and code is None:
                        job.cond.wait(timeout=3.0)
                        batch, code, end_seq = [(s, ev) for s, ev in job.events if s > cursor], job.exit, job.seq
                now = time.monotonic()
                for s, ev in batch:
                    self._emit({**ev, "seq": s})
                    cursor, last_emit = s, now
                if code is not None and cursor >= end_seq:
                    return self._emit({"exit": code})
                if now - last_gpu >= 3.0 and (last_gpu := now) and (g := gpu_stats()):
                    self._emit({"gpu": g})
                    last_emit = now
                elif now - last_emit >= 15.0:
                    self._emit({"ping": 1})
                    last_emit = now
        except (BrokenPipeError, ConnectionResetError, OSError):
            return
    def _route(self):
        if not TOKEN or not hmac.compare_digest(self.headers.get("X-Colabgpu-Token", ""), TOKEN):
            return self._json(401, {"error": "unauthorized"})
        return urllib.parse.urlsplit(self.path)
    def do_GET(self):
        if not (u := self._route()):
            return
        if u.path == "/health":
            return self._json(200, {"ok": True, "uv": bool(find_uv()), "drive": os.path.isdir("/content/drive/MyDrive"), "cwd": WORK})
        qs = urllib.parse.parse_qs(u.query)
        if u.path == "/attach":
            with LOCK:
                job = JOBS.get(qs.get("id", [""])[0])
            return self._stream_job(job, int(qs.get("after", ["0"])[0] or 0)) if job else self._json(404, {"error": "job not found"})
        if u.path != "/pull":
            return self._json(404, {"error": "not found"})
        p, since = qs.get("path", [""])[0], float(qs.get("since", ["0"])[0] or 0)
        target = p if os.path.isabs(p) else os.path.join(WORK, p)
        if not p or not os.path.exists(target):
            return self._json(404, {"error": f"not found: {target}"})
        snap, (tmp, size, count) = time.time(), pack_tgz(target, since)
        with tmp:
            empty = since > 0 and count == 0
            self.send_response(204 if empty else 200)
            for k, v in (("Content-Type", "application/gzip"), ("Content-Length", str(0 if empty else size)), ("X-Colabgpu-Now", f"{snap:.3f}")):
                self.send_header(k, v)
            self.end_headers()
            if not empty:
                shutil.copyfileobj(tmp, self.wfile)
    def do_PUT(self):
        if not (u := self._route()) or u.path != "/sync":
            return u and self._json(404, {"error": "not found"})
        root = urllib.parse.parse_qs(u.query).get("dir", [WORK])[0] or WORK
        try:
            self._json(200, {"ok": True, "files": unpack_tgz(self.rfile, int(self.headers.get("Content-Length", "0")), root), "dir": root})
        except Exception as exc:
            self._json(400, {"error": str(exc)})
    def do_POST(self):
        if not (u := self._route()):
            return
        if u.path == "/kill":
            qs = urllib.parse.parse_qs(u.query)
            with LOCK:
                job = JOBS.get(qs.get("id", [""])[0])
            with job.cond if job else LOCK:
                proc, done = (job.proc, job.exit is not None) if job else (None, True)
            if proc is None or done:
                return self._json(404, {"error": "not running"})
            os.killpg(proc.pid, SIGS.get(qs.get("sig", ["INT"])[0].upper(), signal.SIGINT))
            return self._json(200, {"ok": True})
        if u.path != "/exec":
            return self._json(404, {"error": "not found"})
        spec = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))).decode() or "{}")
        cwd, cmd, jid = (spec.get("cwd") or WORK).strip() or WORK, spec.get("cmd", ""), spec.get("id") or "default"
        os.makedirs(cwd, exist_ok=True)
        with LOCK:
            if not (job := JOBS.get(jid)):
                for k in ([k for k, j in JOBS.items() if j.exit is not None][:max(0, len(JOBS) - MAX_JOBS + 1)]):
                    JOBS.pop(k, None)
                job = JOBS[jid] = Job(cmd, cwd, build_env(spec))
        self._stream_job(job, 0)

class Server(socketserver.ThreadingMixIn, http.server.HTTPServer):
    allow_reuse_address, daemon_threads = True, True
if __name__ == "__main__":
    os.makedirs(WORK, exist_ok=True)
    Server(("127.0.0.1", PORT), Handler).serve_forever()
