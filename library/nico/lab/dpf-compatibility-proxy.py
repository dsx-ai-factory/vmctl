#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import http.server
import http.client
import ipaddress
import json
import re
import socket
import ssl
import sys
import time
import urllib.error
import urllib.parse
import urllib.request


REDFISH_INSTANCES = {
    "1": (
        "192.168.50.250",
        18443,
        "02:00:00:01:00:01",
        "02:00:00:01:00:02",
        "02:00:00:01:00:03",
    ),
    "2": (
        "192.168.50.250",
        18444,
        "02:00:00:02:00:01",
        "02:00:00:02:00:02",
        "02:00:00:02:00:03",
    ),
    "3": (
        "192.168.50.250",
        18445,
        "02:00:00:03:00:01",
        "02:00:00:03:00:02",
        "02:00:00:03:00:03",
    ),
}
REDFISH_INTERFACE = "nico-vm-admin"
CONTROL_PLANE_LINK_LOCAL = "fe80::ff:fe00:1"
NDF_PATH = "/redfish/v1/Chassis/Card1/NetworkAdapters/NvidiaNetworkAdapter/NetworkDeviceFunctions/eth0f0"
SYSTEM_PATH = "/redfish/v1/Systems/Bluefield"
SYSTEM_RESET_PATH = SYSTEM_PATH + "/Actions/ComputerSystem.Reset"
SIMPLE_UPDATE_PATH = "/redfish/v1/UpdateService/Actions/UpdateService.SimpleUpdate"
DPU_INSTALL_PATH = "/dpf/install"
DPU_INSTALL_PORT = 4052
MAX_BFCFG_SIZE = 1 << 20
MAX_SIMPLE_UPDATE_REQUEST = 64 << 10
MAX_DPU_INSTALL_RESPONSE = 4 << 10
DPF_CFG_PATH = "/mnt/etc/cloud/cloud.cfg.d/dpf.cfg"
USER_DATA_PATH = "/mnt/var/lib/cloud/seed/nocloud-net/user-data"
DPU_OS_TARGET = "redfish/v1/UpdateService/FirmwareInventory/DPU_OS"
ALLOWED_BFB_REGISTRY_HOSTS = frozenset({"192.168.50.250"})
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


class NoRedirect(urllib.request.HTTPRedirectHandler):
    def redirect_request(self, request, file_pointer, code, message, headers, url):
        return None


BFCFG_OPENER = urllib.request.build_opener(NoRedirect)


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


def mac_link_local(mac):
    octets = [int(value, 16) for value in mac.split(":")]
    if len(octets) != 6:
        raise ValueError("DPU MAC address is invalid")
    octets[0] ^= 0x02
    interface_id = octets[:3] + [0xFF, 0xFE] + octets[3:]
    address = bytes.fromhex("fe80000000000000") + bytes(interface_id)
    return str(ipaddress.ip_address(address))


def dpu_receiver_connection(dpu_mac):
    destination = mac_link_local(dpu_mac) + "%" + REDFISH_INTERFACE
    source = (
        CONTROL_PLANE_LINK_LOCAL,
        0,
        0,
        socket.if_nametoindex(REDFISH_INTERFACE),
    )
    return http.client.HTTPConnection(
        destination,
        DPU_INSTALL_PORT,
        timeout=5,
        source_address=source,
    )


def bfcfg_url(image_uri, transfer_protocol):
    if not isinstance(image_uri, str) or not image_uri:
        raise ValueError("SimpleUpdate ImageURI is required")
    if transfer_protocol != "HTTP":
        raise ValueError("SimpleUpdate TransferProtocol must be HTTP")
    if "://" not in image_uri:
        image_uri = "http://" + image_uri
    parsed = urllib.parse.urlsplit(image_uri)
    if (
        parsed.scheme != "http"
        or parsed.hostname not in ALLOWED_BFB_REGISTRY_HOSTS
        or parsed.username is not None
        or parsed.password is not None
        or parsed.fragment
    ):
        raise ValueError("SimpleUpdate ImageURI is outside the lab BFB registry")
    request_target = parsed.path
    if parsed.query:
        request_target += "?" + parsed.query
    marker = "/bfb/??"
    if marker not in request_target:
        raise ValueError("SimpleUpdate ImageURI is not a DPF concatenated BFB path")
    files_and_target = request_target.split(marker, 1)[1]
    try:
        files, target = files_and_target.split("?", 1)
    except ValueError as error:
        raise ValueError("SimpleUpdate ImageURI has no concatenation target") from error
    parts = files.split(",")
    if len(parts) != 2 or not parts[0].endswith(".bfb"):
        raise ValueError("SimpleUpdate ImageURI does not contain one BFB and one bf.cfg")
    cfg_path = parts[1]
    if (
        target != "/bfb-to-install"
        or not cfg_path.startswith("bfcfg/")
        or ".." in cfg_path.split("/")
        or not re.fullmatch(r"[A-Za-z0-9_./-]+", cfg_path)
    ):
        raise ValueError("SimpleUpdate ImageURI contains an invalid bf.cfg path")
    return urllib.parse.urlunsplit(
        (parsed.scheme, parsed.netloc, "/bfb/" + cfg_path, "", "")
    )


def simple_update_config_url(request_body):
    try:
        request = json.loads(request_body)
    except (UnicodeDecodeError, json.JSONDecodeError) as error:
        raise ValueError("SimpleUpdate request is not valid JSON") from error
    if not isinstance(request, dict) or set(request) != {
        "ImageURI",
        "Targets",
        "TransferProtocol",
    }:
        raise ValueError("SimpleUpdate request does not match the DPF install shape")
    if request["Targets"] != [DPU_OS_TARGET]:
        raise ValueError("SimpleUpdate target is not the DPU operating system")
    return bfcfg_url(request["ImageURI"], request["TransferProtocol"])


def extract_cloud_init_files(bfcfg):
    if len(bfcfg) > MAX_BFCFG_SIZE:
        raise ValueError("DPF bf.cfg exceeds the compatibility limit")
    try:
        text = bfcfg.decode("utf-8")
    except UnicodeDecodeError as error:
        raise ValueError("DPF bf.cfg is not UTF-8") from error
    files = {}
    lines = text.splitlines(keepends=True)
    index = 0
    header = re.compile(r"^cat << \\EOF > (/.+)\n$")
    while index < len(lines):
        match = header.match(lines[index])
        if match is None:
            index += 1
            continue
        path = match.group(1)
        index += 1
        content = []
        while index < len(lines) and lines[index].rstrip("\r\n") != "EOF":
            content.append(lines[index])
            index += 1
        if index == len(lines):
            raise ValueError("DPF bf.cfg contains an unterminated cloud-init file")
        if path in files:
            raise ValueError("DPF bf.cfg contains a duplicate cloud-init file")
        files[path] = "".join(content).rstrip("\r\n") + "\n"
        index += 1
    if set(files) != {DPF_CFG_PATH, USER_DATA_PATH}:
        raise ValueError("DPF bf.cfg must contain exactly the two cloud-init files")
    if files[DPF_CFG_PATH] != "network:\n  config: disabled\n":
        raise ValueError("DPF bf.cfg contains an unexpected network configuration")
    if not files[USER_DATA_PATH].startswith("#cloud-config\n"):
        raise ValueError("DPF bf.cfg user-data is not cloud-init YAML")
    return {
        "dpf_cfg": files[DPF_CFG_PATH],
        "user_data": files[USER_DATA_PATH],
    }


class ProxyHandler(http.server.BaseHTTPRequestHandler):
    protocol_version = "HTTP/1.1"
    upstream = ""
    redfish_bmc_mac = ""
    redfish_pf_mac = ""
    redfish_dpu_mac = ""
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

    def reset_dpu(self):
        body = b'{"ResetType":"ForceRestart"}'
        with self.upstream_request(
            SYSTEM_RESET_PATH, data=body, method="POST"
        ) as response:
            response.read(MAX_DPU_INSTALL_RESPONSE + 1)
            if response.status not in (200, 202, 204):
                raise OSError("DPU BMC rejected the modeled restart")

    def select_installed_dpu_os(self):
        body = json.dumps(
            {
                "Boot": {
                    "BootSourceOverrideEnabled": "Disabled",
                    "BootSourceOverrideMode": "UEFI",
                    "BootSourceOverrideTarget": "None",
                }
            },
            separators=(",", ":"),
        ).encode()
        with self.upstream_request(SYSTEM_PATH, data=body, method="PATCH") as response:
            response_body = response.read(MAX_DPU_INSTALL_RESPONSE + 1)
            if len(response_body) > MAX_DPU_INSTALL_RESPONSE:
                raise OSError("DPU BMC boot-selection response is too large")
            if response.status not in (200, 204):
                raise OSError("DPU BMC rejected the installed-OS boot selection")

    def install_dpf_payload(self, request_body):
        cfg_url = simple_update_config_url(request_body)
        with BFCFG_OPENER.open(cfg_url, timeout=30) as response:
            length = response.headers.get("Content-Length")
            if length is not None and int(length) > MAX_BFCFG_SIZE:
                raise ValueError("DPF bf.cfg exceeds the compatibility limit")
            bfcfg = response.read(MAX_BFCFG_SIZE + 1)
        payload = json.dumps(
            extract_cloud_init_files(bfcfg), separators=(",", ":")
        ).encode()

        # A prior one-shot Scout boot may still be running. SimpleUpdate models
        # the BMC selecting the installed DPU OS before writing its payload.
        self.select_installed_dpu_os()
        self.reset_dpu()
        last_error = None
        for _attempt in range(90):
            connection = dpu_receiver_connection(self.redfish_dpu_mac)
            try:
                connection.request(
                    "POST",
                    DPU_INSTALL_PATH,
                    body=payload,
                    headers={
                        "Content-Type": "application/json",
                        "Content-Length": str(len(payload)),
                    },
                )
                response = connection.getresponse()
                body = response.read(MAX_DPU_INSTALL_RESPONSE + 1)
                if len(body) > MAX_DPU_INSTALL_RESPONSE:
                    raise OSError("DPU provisioning response is too large")
                if response.status == 204:
                    break
                raise OSError(
                    f"DPU provisioning receiver returned HTTP {response.status}"
                )
            except OSError as error:
                last_error = error
                time.sleep(2)
            finally:
                connection.close()
        else:
            raise OSError("DPU provisioning receiver did not become ready") from last_error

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
            if (
                self.redfish_dpu_mac
                and self.command == "POST"
                and request_path == SIMPLE_UPDATE_PATH
                and length > MAX_SIMPLE_UPDATE_REQUEST
            ):
                raise ValueError("SimpleUpdate request exceeds the compatibility limit")
            data = self.rfile.read(length) if length else None
            if (
                self.redfish_dpu_mac
                and self.command == "POST"
                and request_path == SIMPLE_UPDATE_PATH
            ):
                if self.headers.get_content_type() != "application/json":
                    raise ValueError("SimpleUpdate request must be JSON")
                self.install_dpf_payload(data or b"")
            with self.upstream_request(self.path, data=data) as response:
                status, headers, body = response.status, response.headers, response.read()
            if (
                self.redfish_dpu_mac
                and self.command == "GET"
                and request_path == SYSTEM_PATH
                and status == 200
            ):
                system = json.loads(body)
                system["BootProgress"] = {"OemLastState": "OsIsRunning"}
                body = json.dumps(system, separators=(",", ":")).encode()
                headers["Content-Type"] = "application/json"
            if (
                self.redfish_dpu_mac
                and self.command == "POST"
                and request_path == SIMPLE_UPDATE_PATH
                and status == 202
            ):
                self.reset_dpu()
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
            ProxyHandler.redfish_dpu_mac,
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
