#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import http.server
import json
import ssl
import sys
import urllib.error
import urllib.request


REDFISH_INSTANCES = {
    "1": (
        "192.168.50.250",
        18443,
        "02:00:00:01:00:01",
        "02:00:00:01:00:02",
    ),
    "2": (
        "192.168.50.250",
        18444,
        "02:00:00:02:00:01",
        "02:00:00:02:00:02",
    ),
    "3": (
        "192.168.50.250",
        18445,
        "02:00:00:03:00:01",
        "02:00:00:03:00:02",
    ),
}
REDFISH_INTERFACE = "nico-vm-admin"
NDF_PATH = "/redfish/v1/Chassis/Card1/NetworkAdapters/NvidiaNetworkAdapter/NetworkDeviceFunctions/eth0f0"
SYSTEM_PATH = "/redfish/v1/Systems/Bluefield"
RESPONSE_HEADERS = (
    "Accept-Ranges",
    "Allow",
    "Cache-Control",
    "Content-Encoding",
    "Content-Range",
    "Content-Type",
    "Docker-Content-Digest",
    "Docker-Distribution-Api-Version",
    "ETag",
    "Last-Modified",
    "Link",
    "Location",
    "Retry-After",
)


def neighbor_address(target_mac, interface, arp_path="/proc/net/arp"):
    with open(arp_path, encoding="utf-8") as neighbors:
        next(neighbors, None)
        for line in neighbors:
            fields = line.split()
            if (
                len(fields) >= 6
                and fields[3].lower() == target_mac.lower()
                and fields[5] == interface
            ):
                return fields[0]
    raise OSError(f"neighbor {target_mac} is not available on {interface}")


class ProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    upstream = ""
    redfish_bmc_mac = ""
    redfish_pf_mac = ""
    client_tls = ssl._create_unverified_context()

    def log_message(self, message, *args):
        print(f"{self.address_string()} - {message % args}", flush=True)

    def send_proxy_response(self, status, headers, body):
        self.send_response(status)
        for name in RESPONSE_HEADERS:
            value = headers.get(name)
            if value:
                self.send_header(name, value)
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Connection", "close")
        self.end_headers()
        if self.command != "HEAD":
            self.wfile.write(body)

    def upstream_request(self, path, data=None, method=None):
        upstream = self.upstream
        if self.redfish_bmc_mac:
            address = neighbor_address(self.redfish_bmc_mac, REDFISH_INTERFACE)
            upstream = f"https://{address}:443"
        request = urllib.request.Request(
            upstream + path, data=data, method=method or self.command
        )
        for name, value in self.headers.items():
            if name.lower() not in {
                "accept-encoding",
                "connection",
                "content-length",
                "host",
                "transfer-encoding",
            }:
                request.add_header(name, value)
        if data is not None:
            request.add_header("Content-Length", str(len(data)))
        context = self.client_tls if upstream.startswith("https://") else None
        return urllib.request.urlopen(request, context=context, timeout=120)

    def proxy(self):
        if (
            self.redfish_pf_mac
            and self.command == "GET"
            and self.path.split("?", 1)[0] == NDF_PATH
        ):
            body = json.dumps(
                {
                    "@odata.id": NDF_PATH,
                    "@odata.type": "#NetworkDeviceFunction.v1_7_0.NetworkDeviceFunction",
                    "Id": "eth0f0",
                    "Name": "NetworkDeviceFunction",
                    "NetDevFuncType": "Ethernet",
                    "Ethernet": {"MACAddress": self.redfish_pf_mac, "MTUSize": 1500},
                },
                separators=(",", ":"),
            ).encode()
            self.send_proxy_response(200, {"Content-Type": "application/json"}, body)
            return

        try:
            request_path = self.path.split("?", 1)[0]
            length = int(self.headers.get("Content-Length", "0"))
            if length < 0:
                raise ValueError("request Content-Length must not be negative")
            data = self.rfile.read(length) if length else None
            with self.upstream_request(self.path, data=data) as response:
                status, headers, body = response.status, response.headers, response.read()
            if (
                self.redfish_bmc_mac
                and self.command == "GET"
                and request_path == SYSTEM_PATH
                and status == 200
            ):
                system = json.loads(body)
                system["BootProgress"] = {"OemLastState": "OsIsRunning"}
                body = json.dumps(system, separators=(",", ":")).encode()
                headers["Content-Type"] = "application/json"
            self.send_proxy_response(status, headers, body)
        except (ValueError, json.JSONDecodeError) as error:
            body = json.dumps({"error": str(error)}).encode()
            self.send_proxy_response(400, {"Content-Type": "application/json"}, body)
        except urllib.error.HTTPError as error:
            self.send_proxy_response(error.code, error.headers, error.read())
        except (OSError, urllib.error.URLError) as error:
            content_type = "application/json" if self.redfish_pf_mac else "text/plain"
            body = (
                json.dumps({"error": str(error)}).encode()
                if self.redfish_pf_mac
                else str(error).encode()
            )
            self.send_proxy_response(502, {"Content-Type": content_type}, body)

    do_DELETE = proxy
    do_GET = proxy
    do_HEAD = proxy
    do_PATCH = proxy
    do_POST = proxy
    do_PUT = proxy


def main():
    if len(sys.argv) != 5:
        raise SystemExit(
            "usage: dpf-compatibility-proxy.py registry CERT KEY ignored | redfish INSTANCE CERT KEY"
        )
    mode, argument, cert_file, key_file = sys.argv[1:]
    if mode == "registry":
        listen_ip, listen_port = "192.168.49.250", 32443
        ProxyHandler.upstream = "http://192.168.49.250:32000"
    elif mode == "redfish" and argument in REDFISH_INSTANCES:
        (
            listen_ip,
            listen_port,
            ProxyHandler.redfish_bmc_mac,
            ProxyHandler.redfish_pf_mac,
        ) = REDFISH_INSTANCES[argument]
    else:
        raise SystemExit("proxy mode or Redfish instance is invalid")

    server = http.server.ThreadingHTTPServer((listen_ip, listen_port), ProxyHandler)
    server.daemon_threads = True
    server_tls = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    server_tls.load_cert_chain(cert_file, key_file)
    server.socket = server_tls.wrap_socket(server.socket, server_side=True)
    server.serve_forever()


if __name__ == "__main__":
    main()
