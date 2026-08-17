#!/usr/bin/env python3
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

STATE = Path("/var/lib/nico-tower")


def last_output():
    log = STATE / "deploy.log"
    if not log.exists():
        return ""
    with log.open("rb") as stream:
        stream.seek(max(0, log.stat().st_size - 4096))
        lines = [line.strip() for line in stream.read().decode(errors="replace").splitlines()
                 if line.strip()]
    errors = [line for line in lines
              if any(word in line.lower() for word in
                     ("error", "failed", "failure", "timed out", "timeout", "panic", "fatal"))]
    dpu_errors = [line for line in errors if "ERROR: DPU " in line]
    selected = dpu_errors[:3] if dpu_errors else (errors or lines)[-3:]
    return " | ".join(line[:115] for line in selected)[:350]


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/healthz":
            self.send_error(404)
            return
        if (STATE / "ready").exists():
            status, body = 200, (STATE / "ready").read_bytes()
        elif (STATE / "failed").exists():
            status, body = 500, (STATE / "failed").read_bytes()
        else:
            progress = STATE / "progress"
            stage = progress.read_text().strip() if progress.exists() else "starting"
            body = f"deployment in progress: {stage}\n"
            detail = last_output()
            if detail:
                body += f"last output: {detail}\n"
            status, body = 503, body.encode()
        self.send_response(status)
        self.send_header("Content-Type", "text/plain")
        # HTTP headers are serialized as Latin-1 by BaseHTTPRequestHandler.
        # Upstream installers legitimately emit Unicode status glyphs; replace
        # only characters that cannot be represented in a header while keeping
        # the UTF-8 response body intact for human diagnostics.
        detail = " ".join(body.decode(errors="replace").split())
        detail = detail.encode("latin-1", errors="replace").decode("latin-1")[:512]
        self.send_header("X-VM-Probe-Detail", detail)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        return


HTTPServer(("127.0.0.1", 18080), Handler).serve_forever()
