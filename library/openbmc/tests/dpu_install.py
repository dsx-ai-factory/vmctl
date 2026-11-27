#!/usr/bin/env python3
# SPDX-License-Identifier: MIT
"""Check that a DPU install request stays within the board's configured registry."""
import importlib.util
import io
import json
import tarfile
from pathlib import Path

path = next((Path(__file__).resolve().parents[1] / "meta-vmctl").rglob("files/install.py"))
spec = importlib.util.spec_from_file_location("board_install", path)
install = importlib.util.module_from_spec(spec)
spec.loader.exec_module(install)
registry = "192.168.50.250:30085"
uri = registry + "/bfb/??bundle.bfb,bfcfg/dpu-1?/bfb-to-install"
assert install.selection(uri, registry) == ("bundle.bfb", "bfcfg/dpu-1")
assert install.selection("http://" + uri, registry) == install.selection(uri, registry)
for bad in (uri.replace("250:", "251:"), uri.replace("dpu-1", "../etc/shadow"),
            uri.replace("bundle.bfb", "wrong.bin"), uri + "#fragment",
            uri.replace("dpu-1", "%2e%2e%2fetc")):
    try:
        install.selection(bad, registry)
    except ValueError:
        continue
    raise AssertionError("Accepted invalid registry selection")

def bfb_prefix(members):
    archive = io.BytesIO()
    with tarfile.open(fileobj=archive, mode="w") as writer:
        for name, body in (("manifest.json", {}), ("software-inventory.json", {"Members": members})):
            raw = json.dumps(body).encode()
            info = tarfile.TarInfo(name)
            info.size = len(raw)
            writer.addfile(info, io.BytesIO(raw))
    return archive.getvalue()


members = [{"Name": "BF3_UEFI", "Version": "test-uefi"}, {"Name": "BF3_BSP", "Version": "test-bsp"}]
assert install.inventory_versions(bfb_prefix(members)) == {"DPU_UEFI": "test-uefi", "DPU_BSP": "test-bsp"}
for invalid in (members[:1], members + members, [{"Name": "BF3_UEFI", "Version": ""}]):
    try:
        install.inventory_versions(bfb_prefix(invalid))
    except ValueError:
        continue
    raise AssertionError("Accepted missing or ambiguous BFB inventory")
