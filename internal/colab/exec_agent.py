import codecs, hmac, http.server, json, os, selectors, shutil, signal, socketserver, subprocess, sys, tarfile, tempfile, threading, time, urllib.parse

PORT = int(sys.argv[1]) if len(sys.argv) > 1 else 8123
TOKEN = os.environ.get("COLABGPU_AGENT_TOKEN") or (sys.argv[2] if len(sys.argv) > 2 else "")
PROCS, LOCK = {}, threading.Lock()
SIGS = {"INT": signal.SIGINT, "TERM": signal.SIGTERM, "KILL": signal.SIGKILL}

def find_uv():
    p = os.path.expanduser("~/.local/bin/uv")
    return shutil.which("uv") or (p if os.path.isfile(p) else "")
def gpu_stats():
    try:
        out = subprocess.check_output(["nvidia-smi", "--query-gpu=name,memory.used,memory.total,utilization.gpu", "--format=csv,noheader,nounits"], timeout=2, text=True).splitlines()[0]
        p = [x.strip() for x in out.split(",")]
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
        while length > 0:
            chunk = stream.read(min(length, 65536))
            if not chunk:
                break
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
        files = [os.path.join(b, fn) for b, _, fs in os.walk(target) for fn in fs] if os.path.isdir(target) else [target]
        for fp in files:
            if since <= 0 or os.path.getmtime(fp) > since:
                tf.add(fp, arcname=os.path.relpath(fp, target) if os.path.isdir(target) else os.path.basename(target))
                count += 1
    tmp.seek(0, os.SEEK_END)
    size = tmp.tell()
    tmp.seek(0)
    return tmp, size, count
def build_env(spec):
    env = os.environ.copy()
    env["PATH"] = f"{os.path.expanduser('~/.local/bin')}:{env.get('PATH', '')}"
    env["PYTHONUNBUFFERED"] = "1"
    env.update({str(k): str(v) for k, v in (spec.get("env") or {}).items()})
    if os.path.isdir("/content/drive/MyDrive"):
        env.setdefault("HF_HOME", "/content/drive/MyDrive/colabgpu_cache/hf")
        env.setdefault("UV_CACHE_DIR", "/content/drive/MyDrive/colabgpu_cache/uv")
    return env
def stream_proc(proc, emit):
    sel, last_gpu, last_emit = selectors.DefaultSelector(), 0.0, time.monotonic()
    dec = {proc.stdout.fileno(): ("stdout", codecs.getincrementaldecoder("utf-8")("replace")),
           proc.stderr.fileno(): ("stderr", codecs.getincrementaldecoder("utf-8")("replace"))}
    for fd in dec:
        sel.register(fd, selectors.EVENT_READ)
    try:
        while sel.get_map():
            evs, now = sel.select(timeout=3.0), time.monotonic()
            for key, _ in evs:
                chunk, (name, d) = os.read(key.fd, 8192), dec[key.fd]
                text = d.decode(chunk, False) if chunk else d.decode(b"", True)
                if text:
                    emit({"stream": name, "data": text})
                    last_emit = now
                if not chunk:
                    sel.unregister(key.fd)
                    os.close(key.fd)
            if now - last_gpu >= 3.0:
                last_gpu = now
                if g := gpu_stats():
                    emit({"gpu": g})
                    last_emit = now
            elif now - last_emit >= 15.0:
                emit({"ping": 1})
                last_emit = now
        return proc.wait()
    finally:
        sel.close()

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

    def _route(self):
        if not TOKEN or not hmac.compare_digest(self.headers.get("X-Colabgpu-Token", ""), TOKEN):
            return self._json(401, {"error": "unauthorized"})
        return urllib.parse.urlsplit(self.path)

    def do_GET(self):
        if not (u := self._route()):
            return
        if u.path == "/health":
            return self._json(200, {"ok": True, "uv": bool(find_uv()), "drive": os.path.isdir("/content/drive/MyDrive"), "cwd": "/content/work"})
        if u.path != "/pull":
            return self._json(404, {"error": "not found"})
        qs = urllib.parse.parse_qs(u.query)
        p, since = qs.get("path", [""])[0], float(qs.get("since", ["0"])[0] or 0)
        target = p if os.path.isabs(p) else os.path.join("/content/work", p)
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
        root = urllib.parse.parse_qs(u.query).get("dir", ["/content/work"])[0] or "/content/work"
        try:
            self._json(200, {"ok": True, "files": unpack_tgz(self.rfile, int(self.headers.get("Content-Length", "0")), root), "dir": root})
        except Exception as exc:
            self._json(400, {"error": str(exc)})

    def do_POST(self):
        if not (u := self._route()):
            return
        if u.path == "/kill":
            qs = urllib.parse.parse_qs(u.query)
            jid, sig = qs.get("id", [""])[0], SIGS.get(qs.get("sig", ["INT"])[0].upper(), signal.SIGINT)
            with LOCK:
                proc = PROCS.get(jid)
            if not proc:
                return self._json(404, {"error": "not running"})
            os.killpg(proc.pid, sig)
            return self._json(200, {"ok": True})
        if u.path != "/exec":
            return self._json(404, {"error": "not found"})
        spec = json.loads(self.rfile.read(int(self.headers.get("Content-Length", "0"))).decode() or "{}")
        cwd, cmd = (spec.get("cwd") or "/content/work").strip() or "/content/work", spec.get("cmd", "")
        os.makedirs(cwd, exist_ok=True)
        env, jid = build_env(spec), spec.get("id") or "default"
        self.send_response(200)
        for k, v in (("Content-Type", "application/x-ndjson"), ("Cache-Control", "no-cache"), ("X-Accel-Buffering", "no"), ("Connection", "close")):
            self.send_header(k, v)
        self.end_headers()
        if ("uv " in cmd or cmd.strip().startswith("uv") or os.path.isfile(os.path.join(cwd, "pyproject.toml"))) and not find_uv():
            self._emit({"stream": "stderr", "data": "[colabgpu] installing uv...\n"})
            subprocess.run(["sh", "-c", "curl -LsSf https://astral.sh/uv/install.sh | sh"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE)
        proc = subprocess.Popen(["bash", "-c", cmd], cwd=cwd, env=env, stdout=subprocess.PIPE, stderr=subprocess.PIPE, start_new_session=True)
        with LOCK:
            PROCS[jid] = proc
        try:
            self._emit({"exit": stream_proc(proc, self._emit)})
        finally:
            with LOCK:
                PROCS.pop(jid, None)

class Server(socketserver.ThreadingMixIn, http.server.HTTPServer):
    allow_reuse_address, daemon_threads = True, True

if __name__ == "__main__":
    os.makedirs("/content/work", exist_ok=True)
    Server(("127.0.0.1", PORT), Handler).serve_forever()
