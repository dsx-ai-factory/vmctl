#!/usr/bin/env python3
"""Behavioral NICo FNN adapter for the VM lab.

This is deliberately not an HBN, NVUE, DPF, or BlueField implementation. It
applies a small, versioned projection of NICo VPC state to a real OVS VXLAN
dataplane so the lab can verify lifecycle ownership without hardware.
"""

import hmac
import ipaddress
import json
import os
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
import subprocess
import tempfile
import uuid


STATE_DIR = Path("/var/lib/vm-nico-fnn")
STATE_FILE = STATE_DIR / "state.json"
STATUS_FILE = Path("/run/vm-nico-fnn-ready")
BRIDGE = "br-vpc"
HOST_PORT = "host0"
TUNNEL_PORT = "vxlan0"


def run(*args):
    subprocess.run(args, check=True, text=True, capture_output=True)


def validate(payload):
    required = {"version", "vpc_id", "prefix_id", "vni", "local_ip", "remote_ip"}
    if set(payload) != required:
        raise ValueError(f"expected exactly these keys: {', '.join(sorted(required))}")
    version = payload["version"]
    vni = payload["vni"]
    if not isinstance(version, int) or isinstance(version, bool) or version < 1:
        raise ValueError("version must be a positive integer")
    if not isinstance(vni, int) or isinstance(vni, bool) or not 1 <= vni <= 16777215:
        raise ValueError("vni must be an integer from 1 through 16777215")
    uuid.UUID(payload["vpc_id"])
    uuid.UUID(payload["prefix_id"])
    local_ip = ipaddress.ip_address(payload["local_ip"])
    remote_ip = ipaddress.ip_address(payload["remote_ip"])
    if local_ip.version != 4 or remote_ip.version != 4 or local_ip == remote_ip:
        raise ValueError("local_ip and remote_ip must be distinct IPv4 addresses")
    return payload


def load_state():
    try:
        return json.loads(STATE_FILE.read_text())
    except FileNotFoundError:
        return {"enabled": False, "version": 0}


def save_state(state):
    STATE_DIR.mkdir(mode=0o700, parents=True, exist_ok=True)
    fd, temporary = tempfile.mkstemp(dir=STATE_DIR, prefix="state.", text=True)
    try:
        with os.fdopen(fd, "w") as stream:
            json.dump(state, stream, sort_keys=True)
            stream.write("\n")
            stream.flush()
            os.fsync(stream.fileno())
        os.chmod(temporary, 0o600)
        os.replace(temporary, STATE_FILE)
    finally:
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass


def disable_dataplane():
    run("ovs-vsctl", "--if-exists", "del-br", BRIDGE)


def apply_dataplane(state):
    run("ovs-vsctl", "--may-exist", "add-br", BRIDGE)
    run("ovs-vsctl", "set", "bridge", BRIDGE, "fail_mode=secure", "stp_enable=false")
    run("ovs-vsctl", "--may-exist", "add-port", BRIDGE, HOST_PORT)
    run(
        "ovs-vsctl", "--may-exist", "add-port", BRIDGE, TUNNEL_PORT,
        "--", "set", "interface", TUNNEL_PORT, "type=vxlan",
        f"options:local_ip={state['local_ip']}",
        f"options:remote_ip={state['remote_ip']}",
        f"options:key={state['vni']}",
        f"external_ids:nico-vpc-id={state['vpc_id']}",
        f"external_ids:nico-prefix-id={state['prefix_id']}",
        f"external_ids:nico-config-version={state['version']}",
    )
    run("ip", "link", "set", "dev", HOST_PORT, "up")
    run("ip", "link", "set", "dev", BRIDGE, "up")
    run("ovs-ofctl", "del-flows", BRIDGE)
    run("ovs-ofctl", "add-flow", BRIDGE, "priority=0,actions=normal")


def reconcile(state):
    if state.get("enabled"):
        apply_dataplane(state)
    else:
        disable_dataplane()


class Handler(BaseHTTPRequestHandler):
    server_version = "vm-nico-fnn-adapter/1"

    def authorized(self):
        supplied = self.headers.get("Authorization", "")
        expected = f"Bearer {self.server.token}"
        return hmac.compare_digest(supplied, expected)

    def respond(self, status, body=None):
        encoded = b"" if body is None else json.dumps(body, sort_keys=True).encode() + b"\n"
        self.send_response(status)
        if encoded:
            self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(encoded)))
        self.end_headers()
        self.wfile.write(encoded)

    def authenticate(self):
        if self.authorized():
            return True
        self.respond(401, {"error": "bearer token required"})
        return False

    def do_GET(self):
        if self.path != "/v1/status":
            self.respond(404, {"error": "not found"})
            return
        if not self.authenticate():
            return
        self.respond(200, load_state())

    def do_PUT(self):
        if self.path != "/v1/config":
            self.respond(404, {"error": "not found"})
            return
        if not self.authenticate():
            return
        try:
            length = int(self.headers.get("Content-Length", "0"))
            if length < 2 or length > 16384:
                raise ValueError("request body must be between 2 and 16384 bytes")
            payload = validate(json.loads(self.rfile.read(length)))
            current = load_state()
            if payload["version"] < current.get("version", 0):
                self.respond(409, {"error": "configuration version is stale", "current": current})
                return
            desired = {"enabled": True, **payload}
            apply_dataplane(desired)
            save_state(desired)
            self.respond(200, desired)
        except (ValueError, TypeError, json.JSONDecodeError) as error:
            self.respond(400, {"error": str(error)})
        except subprocess.CalledProcessError as error:
            self.respond(500, {"error": "OVS reconciliation failed", "detail": error.stderr.strip()})

    def do_DELETE(self):
        if self.path != "/v1/config":
            self.respond(404, {"error": "not found"})
            return
        if not self.authenticate():
            return
        current = load_state()
        disable_dataplane()
        disabled = {"enabled": False, "version": current.get("version", 0) + 1}
        save_state(disabled)
        self.respond(200, disabled)

    def log_message(self, message, *args):
        print(f"{self.client_address[0]} {message % args}", flush=True)


def main():
    token = os.environ.get("DPU_ADAPTER_TOKEN", "")
    if len(token) < 16:
        raise SystemExit("DPU_ADAPTER_TOKEN must contain at least 16 characters")
    state = load_state()
    reconcile(state)
    STATUS_FILE.touch(mode=0o600)
    server = ThreadingHTTPServer(("0.0.0.0", 9480), Handler)
    server.token = token
    server.serve_forever()


if __name__ == "__main__":
    main()
