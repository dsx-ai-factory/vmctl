#!/usr/bin/env python3
from http.server import BaseHTTPRequestHandler, HTTPServer
from pathlib import Path

STATE = Path("/var/lib/nico-tower")


class Handler(BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path != "/healthz":
            self.send_error(404)
            return
        if (STATE / "ready").exists():
            status, body = 200, b"ready\n"
        elif (STATE / "failed").exists():
            status, body = 500, (STATE / "failed").read_bytes()
        else:
            status, body = 503, b"deployment in progress\n"
        self.send_response(status)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, format, *args):
        return


HTTPServer(("127.0.0.1", 18080), Handler).serve_forever()
