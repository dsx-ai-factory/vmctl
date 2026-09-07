#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import hashlib
import http.server
import ipaddress
import json
import os
import socket
import subprocess
import tempfile


LISTEN_PORT = 4052
INSTALL_PATH = "/dpf/install"
MAX_PAYLOAD_SIZE = 1 << 20
CONTROL_PLANE_LINK_LOCAL = ipaddress.ip_address("fe80::ff:fe00:1")
DPF_CFG_PATH = "/etc/cloud/cloud.cfg.d/dpf.cfg"
DATASOURCE_CFG_PATH = "/etc/cloud/cloud.cfg.d/nico-local-dpf-seed.cfg"
USER_DATA_PATH = "/var/lib/cloud/seed/nocloud-net/user-data"
META_DATA_PATH = "/var/lib/cloud/seed/nocloud-net/meta-data"
STATE_PATH = "/var/lib/nico-local/dpf-provisioning-payload.sha256"
DATASOURCE_CFG = b"datasource:\n  NoCloud:\n    fs_label: null\n"


def atomic_write(path, content, mode):
    directory = os.path.dirname(path)
    os.makedirs(directory, mode=0o755, exist_ok=True)
    descriptor, temporary = tempfile.mkstemp(prefix=".nico-dpf-", dir=directory)
    try:
        os.fchmod(descriptor, mode)
        with os.fdopen(descriptor, "wb") as output:
            descriptor = -1
            output.write(content)
            output.flush()
            os.fsync(output.fileno())
        os.replace(temporary, path)
        directory_descriptor = os.open(directory, os.O_RDONLY | os.O_DIRECTORY)
        try:
            os.fsync(directory_descriptor)
        finally:
            os.close(directory_descriptor)
    finally:
        if descriptor >= 0:
            os.close(descriptor)
        try:
            os.unlink(temporary)
        except FileNotFoundError:
            pass


def validate_payload(raw):
    try:
        payload = json.loads(raw)
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise ValueError("provisioning payload is not valid JSON") from error
    if not isinstance(payload, dict) or set(payload) != {"dpf_cfg", "user_data"}:
        raise ValueError("provisioning payload must contain exactly dpf_cfg and user_data")
    dpf_cfg = payload["dpf_cfg"]
    user_data = payload["user_data"]
    if dpf_cfg != "network:\n  config: disabled\n":
        raise ValueError("provisioning payload has an unexpected dpf.cfg")
    if not isinstance(user_data, str) or not user_data.startswith("#cloud-config\n"):
        raise ValueError("provisioning payload user_data is not cloud-init YAML")
    if "\x00" in user_data:
        raise ValueError("provisioning payload user_data contains a NUL byte")
    return dpf_cfg.encode(), user_data.encode()


def file_matches(path, content, mode):
    try:
        metadata = os.stat(path)
        with open(path, "rb") as source:
            return source.read() == content and metadata.st_mode & 0o777 == mode
    except FileNotFoundError:
        return False


def install_payload(raw):
    dpf_cfg, user_data = validate_payload(raw)
    digest = hashlib.sha256(raw).hexdigest().encode()
    state = digest + b"\n"
    meta_data = b"instance-id: nico-local-dpf-" + digest + b"\n"
    expected = (
        (DPF_CFG_PATH, dpf_cfg, 0o644),
        (DATASOURCE_CFG_PATH, DATASOURCE_CFG, 0o644),
        (USER_DATA_PATH, user_data, 0o600),
        (META_DATA_PATH, meta_data, 0o600),
        (STATE_PATH, state, 0o600),
    )
    if all(file_matches(*item) for item in expected):
        return

    atomic_write(DPF_CFG_PATH, dpf_cfg, 0o644)
    # vm supplies its first-boot environment on a CIDATA disk. Once Redfish
    # installs DPF's payload, force NoCloud to consume the official on-disk
    # seed instead of allowing that still-attached disk to override it.
    atomic_write(DATASOURCE_CFG_PATH, DATASOURCE_CFG, 0o644)
    atomic_write(USER_DATA_PATH, user_data, 0o600)
    atomic_write(META_DATA_PATH, meta_data, 0o600)
    subprocess.run(
        ["cloud-init", "clean", "--logs"],
        stdin=subprocess.DEVNULL,
        stdout=subprocess.DEVNULL,
        stderr=subprocess.DEVNULL,
        check=True,
    )
    atomic_write(STATE_PATH, state, 0o600)


class Receiver(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"

    def log_message(self, message, *args):
        # Never log a request body: DPF user-data contains bootstrap credentials.
        print(f"{self.client_address[0]} - {message % args}", flush=True)

    def respond(self, status, message=b""):
        self.send_response(status)
        self.send_header("Content-Type", "text/plain")
        self.send_header("Content-Length", str(len(message)))
        self.send_header("Connection", "close")
        self.end_headers()
        if message:
            self.wfile.write(message)

    def do_POST(self):
        try:
            peer = ipaddress.ip_address(self.client_address[0].split("%", 1)[0])
        except ValueError:
            self.respond(403, b"provisioning source is invalid\n")
            return
        if peer != CONTROL_PLANE_LINK_LOCAL:
            self.respond(403, b"provisioning source is not authorized\n")
            return
        if self.path != INSTALL_PATH:
            self.respond(404, b"provisioning endpoint was not found\n")
            return
        if self.headers.get_content_type() != "application/json":
            self.respond(415, b"provisioning payload must be JSON\n")
            return
        try:
            length = int(self.headers.get("Content-Length", ""))
        except ValueError:
            self.respond(400, b"provisioning payload length is invalid\n")
            return
        if length <= 0 or length > MAX_PAYLOAD_SIZE:
            self.respond(413, b"provisioning payload length is outside the limit\n")
            return
        raw = self.rfile.read(length)
        if len(raw) != length:
            self.respond(400, b"provisioning payload is incomplete\n")
            return
        try:
            install_payload(raw)
        except (OSError, subprocess.SubprocessError, ValueError):
            self.respond(400, b"provisioning payload could not be installed\n")
            return
        self.respond(204)


class IPv6HTTPServer(http.server.ThreadingHTTPServer):
    address_family = socket.AF_INET6


def main():
    server = IPv6HTTPServer(("::", LISTEN_PORT), Receiver)
    server.daemon_threads = True
    server.serve_forever()


if __name__ == "__main__":
    main()
