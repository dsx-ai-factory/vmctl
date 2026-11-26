#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Consume only vmctl's environment file from the read-only NoCloud drive."""
import os
from pathlib import Path
from pwd import getpwnam
import re
import shlex
import subprocess

import yaml

seed = Path("/run/vmctl-cidata")
state = Path("/var/lib/vmctl-seed")
config = yaml.safe_load((seed / "user-data").read_bytes())
entries = [entry["content"] for entry in config["write_files"]
           if entry["path"] == "/etc/vm/environment"]
if len(entries) != 1:
    raise ValueError("Expected one vmctl environment")
os.umask(0o077)
environment = Path("/etc/vm/environment")
environment.parent.mkdir(exist_ok=True)
environment.write_text(entries[0])
values = dict(word.split("=", 1) for word in shlex.split(entries[0]))
key = values["VM_SSH_AUTHORIZED_KEY"]
if not re.fullmatch(r"ssh-ed25519 [A-Za-z0-9+/=]+(?: [^\r\n]*)?", key):
    raise ValueError("Invalid vmctl SSH public key")
ssh = Path(getpwnam("root").pw_dir) / ".ssh"
ssh.mkdir(mode=0o700, exist_ok=True)
(ssh / "authorized_keys").write_text(key + "\n")
if "BMC_ROOT_PASSWORD_HASH" in values and not state.exists():
    hashed = values["BMC_ROOT_PASSWORD_HASH"]
    if not re.fullmatch(r"\$6\$[./A-Za-z0-9]{1,16}\$[./A-Za-z0-9]{86}", hashed):
        raise ValueError("Expected a SHA-512 crypt password hash")
    subprocess.run(["chpasswd", "-e"], input="root:" + hashed + "\n", text=True, check=True)
    state.touch(mode=0o600)
