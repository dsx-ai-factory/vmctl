#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
config=${1:?HBN supervisor configuration path is required}
# With hostPID, Supervisor is no longer PID 1. python-daemon consequently
# detaches NVUE, and Supervisor starts duplicate instances against one store.
sed -i 's|^command = /usr/bin/python3 /usr/sbin/nvued --daemon$|command = /usr/bin/python3 /usr/sbin/nvued|' "$config"
grep -Fqx 'command = /usr/bin/python3 /usr/sbin/nvued' "$config"
# nl2doca cannot offload into a veth. Leave it explicitly STOPPED instead of
# reporting a waiting wrapper as healthy hardware. Preserve all other programs.
python3 - "$config" <<'PY'
import configparser
import sys

path = sys.argv[1]
# Supervisor permits duplicate sections (the HBN 3.4 image contains two
# decrypt-user-add sections). Preserve its last-value-wins merge semantics.
config = configparser.ConfigParser(interpolation=None, strict=False)
with open(path) as stream:
    config.read_file(stream)
sections = [name for name in config.sections()
            if name.replace(" ", "") == "program:nl2doca"]
if len(sections) != 1:
    sys.exit("expected one nl2doca supervisor program; inspect the HBN image version")
config[sections[0]]["autostart"] = "false"
config[sections[0]]["autorestart"] = "false"
# Native NVUE starts the reload program on apply. The physical reload helper
# explicitly starts a stopped nl2doca, overriding autostart=false. On modeled
# hardware, keep the real offload daemon stopped at this configuration boundary
# as well. supervisorctl stop is idempotent in the pinned HBN image.
reload_sections = [name for name in config.sections()
                   if name.replace(" ", "") == "program:nl2doca-reload"]
if len(reload_sections) != 1:
    sys.exit("expected one nl2doca reload program; inspect the HBN image version")
config[reload_sections[0]]["command"] = "/usr/bin/supervisorctl stop nl2doca"
with open(path, "w") as stream:
    config.write(stream)
PY
