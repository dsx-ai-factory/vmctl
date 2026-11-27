#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""DPF BFB installation on a bound vmctl target using its EFI installer media."""
import asyncio
import hashlib
import http.client
import http.server
import io
import ipaddress
import json
from pathlib import Path
import re
import secrets
import shutil
import subprocess
import tarfile
import tempfile
import threading
import time

from dbus_next import BusType, DBusError, PropertyAccess
from dbus_next.aio import MessageBus
from dbus_next.service import ServiceInterface, dbus_property, method

SERVICE = "com.nvidia.Vmctl.DpuInstall"
ROOT = "/com/nvidia/Vmctl/DpuInstall"
ACTIVATION = "xyz.openbmc_project.Software.Activation"
PROGRESS = "xyz.openbmc_project.Software.ActivationProgress"
STATE = Path("/var/lib/vmctl-dpu-install/job.json")
RUNTIME = Path("/run/vmctl")


def selection(uri, registry):
    prefix = registry + "/bfb/??"
    if uri.startswith("http://"):
        uri = uri[7:]
    if not uri.startswith(prefix):
        raise ValueError("ImageURI does not select the configured registry")
    match = re.fullmatch(r"([A-Za-z0-9_-][A-Za-z0-9._-]*\.bfb),(bfcfg/[A-Za-z0-9_-][A-Za-z0-9._-]*)\?/bfb-to-install",
                         uri[len(prefix):])
    if not match:
        raise ValueError("Invalid DPF BFB and configuration selection")
    return match.groups()


def fetch(registry, path, stream, limit):
    conn = http.client.HTTPConnection(registry, timeout=60)
    try:
        conn.request("GET", "/bfb/" + path)
        resp = conn.getresponse()
        if resp.status != 200:
            raise ValueError(f"Registry returned HTTP {resp.status}")
        total = 0
        while block := resp.read(1024 * 1024):
            total += len(block)
            if total > limit:
                raise ValueError("Registry object exceeds size limit")
            stream.write(block)
    finally:
        conn.close()


def inventory_versions(prefix):
    with tarfile.open(fileobj=io.BytesIO(prefix), mode="r|") as archive:
        manifest = archive.next()
        if not manifest or manifest.name != "manifest.json" or not manifest.isfile() or manifest.size > 65536:
            raise ValueError("Invalid virtual BFB manifest")
        member = archive.next()
        if not member or member.name != "software-inventory.json" or not member.isfile() or member.size > 65536:
            raise ValueError("Missing virtual BFB software inventory")
        inventory = json.load(archive.extractfile(member))
    names = {"BF3_BSP": "DPU_BSP", "BF3_UEFI": "DPU_UEFI"}
    versions = {}
    for entry in inventory["Members"]:
        name = names.get(entry.get("Name"))
        if name:
            version = entry.get("Version")
            if name in versions or not isinstance(version, str) or not re.fullmatch(r"[A-Za-z0-9][A-Za-z0-9_.+-]{0,127}", version):
                raise ValueError("Invalid BFB component version")
            versions[name] = version
    if len(versions) != len(names):
        raise ValueError("Incomplete BFB software inventory")
    return versions


def read_versions(registry, bfb):
    limit = 136 * 1024
    conn = http.client.HTTPConnection(registry, timeout=20)
    try:
        conn.request("GET", "/bfb/" + bfb, headers={"Range": f"bytes=0-{limit-1}"})
        response = conn.getresponse()
        if response.status not in (200, 206):
            raise ValueError(f"Registry inventory returned HTTP {response.status}")
        return inventory_versions(response.read(limit))
    finally:
        conn.close()


class InstalledVersion(ServiceInterface):
    def __init__(self, version):
        super().__init__("xyz.openbmc_project.Software.Version")
        self.version = version

    @dbus_property(access=PropertyAccess.READ)
    def Version(self) -> 's':
        return self.version

    @dbus_property(access=PropertyAccess.READ)
    def Purpose(self) -> 's':
        return self.name + ".VersionPurpose.Other"


def virsh(*args):
    return subprocess.run(["/usr/libexec/vm-bmc-virsh", *args], check=True,
                          capture_output=True, text=True, timeout=180).stdout.strip()


def insert_media(work, image):
    # The shim accepts HTTP media and verifies its digest. Serve only the
    # private staged file, through a random loopback path, for this one upload.
    token = "/" + secrets.token_hex(24)
    class Handler(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_GET(self):
            if self.path != token:
                self.send_error(404)
                return
            self.send_response(200)
            self.send_header("Content-Length", str(image.stat().st_size))
            self.end_headers()
            with image.open("rb") as source:
                shutil.copyfileobj(source, self.wfile)

    with http.server.HTTPServer(("127.0.0.1", 0), Handler) as server:
        thread = threading.Thread(target=server.serve_forever, daemon=True)
        thread.start()
        try:
            xml = work / "disk.xml"
            xml.write_text(f"""<disk type="network" device="cdrom"><driver name="qemu" type="raw"/>
<source protocol="http" name="{token}"><host name="127.0.0.1" port="{server.server_port}"/></source>
<target dev="sdc" bus="sata"/><readonly/><alias name="ua-bmc-mock-vmedia-ConfigCd"/></disk>""")
            virsh("update-device", "power-target", str(xml), "--config")
        finally:
            server.shutdown()
            thread.join()
    listing = virsh("domblklist", "--details", "power-target")
    ids = re.findall(r"^file cdrom sdc vm-media://([^\s]+)$", listing, re.MULTILINE)
    if len(ids) != 1:
        raise ValueError("Bound target did not acknowledge the configuration medium")
    return ids[0]


def stage_and_boot(job, registry, template_digest):
    bfb, cfg = selection(job["uri"], registry)
    versions = read_versions(registry, bfb)
    config = io.BytesIO()
    fetch(registry, cfg, config, 128 * 1024)
    body = config.getvalue().decode()
    if not body or "\0" in body:
        raise ValueError("Invalid installer configuration")
    request = {"version": 1, "request_id": job["id"], "bfb_url": f"http://{registry}/bfb/{bfb}", "bf_cfg": body}
    with tempfile.TemporaryDirectory() as directory:
        work = Path(directory)
        image = work / "installer.img"
        with image.open("w+b") as f:
            fetch(registry, "vmctl-installer.img", f, 512 * 1024 * 1024)
            f.seek(0)
            if hashlib.file_digest(f, "sha256").hexdigest() != template_digest:
                raise ValueError("Installer template checksum mismatch")
        subprocess.run(["mcopy", "-o", "-i", str(image) + "@@1048576", "-", "::/NICO/REQUEST.JSON"],
                       input=json.dumps(request).encode(), check=True, timeout=20, capture_output=True)
        media = insert_media(work, image)
        pending = json.loads(virsh("boot-selection", "power-target")).get("pending") or {}
        if pending.get("boot_device") == "network":
            virsh("boot-default", "power-target")
        elif pending.get("boot_device") == "media" and pending.get("media_id") != media:
            raise ValueError("A different boot medium is pending")
        virsh("boot-once-media", "power-target", media)
        state = virsh("domstate", "power-target")
        if state not in ("running", "shut off"):
            raise ValueError("Unknown target power state")
        virsh("reset" if state == "running" else "start", "power-target")
        return versions


def target_phase(request_id):
    mac = bytearray.fromhex(json.loads((RUNTIME / "profile.json").read_text())["OobMAC"].replace(":", ""))
    mac[0] ^= 2
    address = ipaddress.IPv6Address(bytes.fromhex("fe80000000000000") + mac[:3] + b"\xff\xfe" + mac[3:])
    conn = http.client.HTTPConnection(str(address) + "%eth0", 18580, timeout=3)
    try:
        conn.request("GET", "/installation-status")
        response = conn.getresponse()
        if response.status == 200:
            status = json.loads(response.read(4097))
            if status.get("request_id") == request_id:
                return status.get("phase")
    except (OSError, ValueError, http.client.HTTPException):
        pass
    finally:
        conn.close()
    return None


class Activation(ServiceInterface):
    def __init__(self):
        super().__init__(ACTIVATION)
        self.state = "Activating"

    @dbus_property(access=PropertyAccess.READ)
    def Activation(self) -> 's':
        return ACTIVATION + ".Activations." + self.state

    def finish(self, ok):
        self.state = "Active" if ok else "Failed"
        self.emit_properties_changed({"Activation": self.Activation})


class Progress(ServiceInterface):
    def __init__(self):
        super().__init__(PROGRESS)
        self.value = 0

    @dbus_property(access=PropertyAccess.READ)
    def Progress(self) -> 'y':
        return self.value

    def report(self, value):
        self.value = value
        self.emit_properties_changed({"Progress": value})


class Job(ServiceInterface):
    def __init__(self, record, registry, digest, publish_versions):
        super().__init__("com.nvidia.Vmctl.InstallJob")
        self.record = record
        self.registry = registry
        self.digest = digest
        self.publish_versions = publish_versions
        self.activation = Activation()
        self.progress = Progress()
        self.worker = None

    def phase(self, phase):
        self.record["phase"] = phase
        tmp = STATE.with_suffix(".tmp")
        tmp.write_text(json.dumps(self.record))
        tmp.replace(STATE)

    async def install_inventory(self):
        if not self.record.get("versions"):
            bfb, _ = selection(self.record["uri"], self.registry)
            self.record["versions"] = await asyncio.to_thread(read_versions, self.registry, bfb)
        self.publish_versions(self.record["versions"])

    @method()
    def Start(self):
        if self.worker is None or self.worker.done():
            self.worker = asyncio.create_task(self.run())

    async def run(self):
        try:
            if self.record["phase"] == "Prepared":
                self.phase("Starting")
                self.record["versions"] = await asyncio.to_thread(stage_and_boot, self.record, self.registry, self.digest)
                self.phase("Watching")
            # Recover an interrupted launch by observing the original request,
            # never by resetting the target a second time.
            while self.record["phase"] in ("Starting", "Watching"):
                phase = await asyncio.to_thread(target_phase, self.record["id"])
                if phase == "booted":
                    await self.install_inventory()
                    self.phase("Completed")
                    break
                if phase in ("failed", "error") or time.time() > self.record["deadline"]:
                    raise ValueError("Installer failed or timed out")
                self.progress.report(50 if phase == "installing" else 1)
                await asyncio.sleep(5)
        except Exception as error:
            print(f"Install failed: {type(error).__name__}: {error}", flush=True)
            self.phase("Failed")
        ok = self.record["phase"] == "Completed"
        if ok:
            self.progress.report(100)
        self.activation.finish(ok)


class Installer(ServiceInterface):
    def __init__(self, bus):
        super().__init__(SERVICE)
        self.bus = bus
        self.registry = (RUNTIME / "dpu-install-registry").read_text().strip()
        self.digest = (RUNTIME / "dpu-installer-sha256").read_text().strip()
        self.installed = {}
        self.job = None
        if STATE.exists():
            self.publish(json.loads(STATE.read_text()))
            if self.job.record["phase"] == "Completed" and self.job.record.get("versions"):
                self.publish_versions(self.job.record["versions"])
            if self.job.record["phase"] in ("Starting", "Watching"):
                self.job.Start()

    def publish_versions(self, versions):
        for name, value in versions.items():
            obj = self.installed.get(name)
            if obj is None:
                obj = InstalledVersion(value)
                self.bus.export("/xyz/openbmc_project/software/" + name, obj)
                self.installed[name] = obj
            elif obj.version != value:
                obj.version = value
                obj.emit_properties_changed({"Version": value})

    def publish(self, record):
        self.job = Job(record, self.registry, self.digest, self.publish_versions)
        path = ROOT + "/" + record["id"]
        for interface in (self.job, self.job.activation, self.job.progress):
            self.bus.export(path, interface)
        return path

    @method()
    async def GetBootProgress(self) -> 's':
        job = self.job
        if not job or job.record["phase"] != "Completed":
            return ""
        phase = await asyncio.to_thread(target_phase, job.record["id"])
        if phase != "booted" or self.job is not job:
            return ""
        if not self.installed:
            await job.install_inventory()
            if self.job is not job:
                return ""
            job.phase("Completed")
        return "OsIsRunning"

    @method()
    def Prepare(self, uri: 's') -> 'o':
        try:
            selection(uri, self.registry)
        except ValueError as error:
            raise DBusError("org.freedesktop.DBus.Error.InvalidArgs", str(error)) from error
        if Path("/var/lib/vmctl-rshim-owner").read_text().strip() != "Bmc":
            raise DBusError("org.freedesktop.DBus.Error.Failed", "BMC RShim must be selected")
        if self.job:
            record = self.job.record
            if record["uri"] == uri:
                return ROOT + "/" + record["id"]
            if record["phase"] not in ("Completed", "Failed"):
                raise DBusError("org.freedesktop.DBus.Error.LimitsExceeded", "Install in progress")
            self.bus.unexport(ROOT + "/" + record["id"])
        path = self.publish({"uri": uri, "id": secrets.token_hex(16), "deadline": time.time() + 1800,
                             "phase": "Prepared"})
        self.job.phase("Prepared")
        return path


async def main():
    bus = await MessageBus(bus_type=BusType.SYSTEM).connect()
    bus.export(ROOT, Installer(bus))
    await bus.request_name("xyz.openbmc_project.Software.VmctlDPU")
    await bus.request_name(SERVICE)
    await bus.wait_for_disconnect()


if __name__ == "__main__":
    asyncio.run(main())
