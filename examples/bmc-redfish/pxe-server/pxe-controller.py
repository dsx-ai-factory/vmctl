#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import base64
import json
import os
import ssl
import urllib.error
import urllib.parse
import urllib.request
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

ADDRESS = "10.90.0.2"
DATA_DIR = "/srv/http"
STATE_DIR = "/var/lib/bmc-pxe"
NODES = {
    "020000000021": {"name": "node-1", "bmc": "https://10.90.0.11"},
    "020000000022": {"name": "node-2", "bmc": "https://10.90.0.12"},
}


def stage(node):
    path = os.path.join(STATE_DIR, "stage", node)
    try:
        with open(path, encoding="utf-8") as stream:
            return stream.read().strip()
    except FileNotFoundError:
        return "inventory"


def set_stage(node, value):
    path = os.path.join(STATE_DIR, "stage", node)
    temporary = path + ".tmp"
    with open(temporary, "w", encoding="utf-8") as stream:
        stream.write(value + "\n")
    os.replace(temporary, path)


def normalize_mac(raw):
    return "".join(character for character in raw.lower() if character in "0123456789abcdef")


def redfish_reset(bmc):
    body = json.dumps({"ResetType": "ForceRestart"}).encode()
    request = urllib.request.Request(
        bmc + "/redfish/v1/Systems/1/Actions/ComputerSystem.Reset",
        data=body,
        method="POST",
        headers={
            "Authorization": "Basic " + base64.b64encode(b"admin:redfish").decode(),
            "Content-Type": "application/json",
        },
    )
    context = ssl._create_unverified_context()
    with urllib.request.urlopen(request, context=context, timeout=10) as response:
        if response.status != 204:
            raise RuntimeError("Redfish reset returned HTTP %d" % response.status)


def inventory_user_data(node, bmc):
    return """#cloud-config
autoinstall:
  version: 1
  early-commands:
    - |
      baseline=""
      while [ -z "$baseline" ]; do
        baseline=$(curl -ksu admin:redfish {bmc}/redfish/v1/Systems/1 | sed -n 's/.*"ResetGeneration": *\\([0-9][0-9]*\\).*/\\1/p')
        [ -n "$baseline" ] || sleep 2
      done
      {{
        echo node={node}
        uname -a
        sed -n '1,40p' /proc/cpuinfo
        cat /proc/meminfo
        lsblk
        ip link
      }} >/tmp/{node}-inventory.txt
      until curl -fsS --data-binary @/tmp/{node}-inventory.txt http://{address}/inventory/{node}; do sleep 2; done
      while :; do
        generation=$(curl -ksu admin:redfish {bmc}/redfish/v1/Systems/1 | sed -n 's/.*"ResetGeneration": *\\([0-9][0-9]*\\).*/\\1/p')
        [ -n "$generation" ] && [ "$generation" -gt "$baseline" ] && break
        sleep 2
      done
      sync
      reboot -f
""".format(node=node, bmc=bmc, address=ADDRESS)


def install_user_data(node):
    with open("/etc/bmc-pxe/authorized-key", encoding="utf-8") as stream:
        authorized_key = stream.read().strip()
    return """#cloud-config
autoinstall:
  version: 1
  locale: en_US.UTF-8
  keyboard:
    layout: us
  source:
    id: ubuntu-server-minimal
  apt:
    fallback: offline-install
    geoip: false
  storage:
    layout:
      name: direct
  identity:
    hostname: bmc-{node}
    username: vm
    password: "$6$bmc$2THZ7JxjEds0TJePsf7KcJ/.vHNG9G7RR85jKF0FjnXAYadLK5WwtH/r90BL9nUGrZovgHFiMKrSEwZPmFhqL1"
  ssh:
    install-server: true
    allow-pw: false
    authorized-keys:
      - {authorized_key}
  user-data:
    disable_root: true
    ssh_pwauth: false
    write_files:
      - path: /etc/sudoers.d/90-vm
        owner: root:root
        permissions: '0440'
        content: |
          vm ALL=(ALL) NOPASSWD:ALL
      - path: /etc/systemd/system/vm-vsock-ssh.service
        owner: root:root
        permissions: '0644'
        content: |
          [Unit]
          Description=Bridge VM vsock to local SSH
          After=ssh.service
          Requires=ssh.service
          [Service]
          ExecStart=/usr/bin/socat VSOCK-LISTEN:22,reuseaddr,fork TCP:127.0.0.1:22
          Restart=always
          [Install]
          WantedBy=multi-user.target
    runcmd:
      - [passwd, -l, vm]
      - [systemctl, enable, --now, vm-vsock-ssh.service]
  packages: [socat]
  shutdown: reboot
""".format(node=node, authorized_key=authorized_key)


class Handler(BaseHTTPRequestHandler):
    server_version = "bmc-pxe/1"

    def reply(self, status, body=b"", content_type="text/plain"):
        if isinstance(body, str):
            body = body.encode()
        self.send_response(status)
        self.send_header("Content-Type", content_type)
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def node_from_query(self, query):
        mac = normalize_mac(urllib.parse.parse_qs(query).get("mac", [""])[0])
        return NODES.get(mac)

    def serve_artifact(self, name):
        path = os.path.join(DATA_DIR, name)
        size = os.path.getsize(path)
        start, end = 0, size - 1
        status = 200
        range_header = self.headers.get("Range")
        if range_header and range_header.startswith("bytes="):
            bounds = range_header[6:].split("-", 1)
            start = int(bounds[0] or 0)
            end = min(int(bounds[1]) if bounds[1] else end, end)
            status = 206
        length = end - start + 1
        self.send_response(status)
        self.send_header("Content-Type", "application/octet-stream")
        self.send_header("Content-Length", str(length))
        self.send_header("Accept-Ranges", "bytes")
        if status == 206:
            self.send_header("Content-Range", "bytes %d-%d/%d" % (start, end, size))
        self.end_headers()
        if self.command == "HEAD":
            return
        with open(path, "rb") as stream:
            stream.seek(start)
            remaining = length
            while remaining:
                chunk = stream.read(min(1024 * 1024, remaining))
                if not chunk:
                    break
                self.wfile.write(chunk)
                remaining -= len(chunk)

    def do_HEAD(self):
        self.do_GET()

    def do_GET(self):
        parsed = urllib.parse.urlparse(self.path)
        if parsed.path == "/boot.ipxe":
            node = self.node_from_query(parsed.query)
            if node is None:
                self.reply(404, "unknown PXE client MAC\n")
                return
            current_stage = stage(node["name"])
            seed = "http://%s/seed/%s/%s/" % (ADDRESS, current_stage, node["name"])
            script = """#!ipxe
kernel http://{address}/vmlinuz initrd=initrd BOOTIF=01-${{net0/mac:hexhyp}} ip=:::::BOOTIF:dhcp url=http://{address}/ubuntu-26.04-live-server-amd64.iso autoinstall ds=nocloud-net;s={seed}
initrd http://{address}/initrd
boot
""".format(address=ADDRESS, seed=seed)
            self.reply(200, script)
        elif parsed.path in ("/vmlinuz", "/initrd", "/ubuntu-26.04-live-server-amd64.iso"):
            self.serve_artifact(parsed.path[1:])
        elif parsed.path == "/status":
            result = {node["name"]: stage(node["name"]) for node in NODES.values()}
            self.reply(200, json.dumps(result), "application/json")
        elif parsed.path.startswith("/seed/"):
            parts = parsed.path.strip("/").split("/")
            if len(parts) != 4 or parts[0] != "seed":
                self.reply(404)
                return
            _, requested_stage, name, filename = parts
            node = next((item for item in NODES.values() if item["name"] == name), None)
            if node is None:
                self.reply(404)
            elif filename == "user-data" and requested_stage == "inventory":
                self.reply(200, inventory_user_data(name, node["bmc"]))
            elif filename == "user-data" and requested_stage == "install":
                self.reply(200, install_user_data(name))
            elif filename == "meta-data":
                self.reply(200, "instance-id: bmc-%s-%s\nlocal-hostname: bmc-%s\n" % (requested_stage, name, name))
            elif filename in ("vendor-data", "network-config"):
                self.reply(200, "")
            else:
                self.reply(404)
        else:
            self.reply(404)

    def do_POST(self):
        parsed = urllib.parse.urlparse(self.path)
        if not parsed.path.startswith("/inventory/"):
            self.reply(404)
            return
        name = parsed.path.rsplit("/", 1)[-1]
        node = next((item for item in NODES.values() if item["name"] == name), None)
        if node is None:
            self.reply(404, "unknown node\n")
            return
        length = int(self.headers.get("Content-Length", "0"))
        report = self.rfile.read(min(length, 1024 * 1024))
        with open(os.path.join(STATE_DIR, "inventory", name + ".txt"), "wb") as stream:
            stream.write(report)
        set_stage(name, "install")
        try:
            redfish_reset(node["bmc"])
        except (OSError, RuntimeError, urllib.error.URLError) as error:
            set_stage(name, "inventory")
            self.reply(502, "Redfish reset failed: %s\n" % error)
            return
        self.reply(202, "inventory accepted; Redfish ForceRestart requested\n")

    def log_message(self, message, *args):
        print("%s - %s" % (self.address_string(), message % args), flush=True)


for directory in (os.path.join(STATE_DIR, "stage"), os.path.join(STATE_DIR, "inventory")):
    os.makedirs(directory, exist_ok=True)
ThreadingHTTPServer(("0.0.0.0", 80), Handler).serve_forever()
