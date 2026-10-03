#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu
config=${1:?HBN supervisor configuration path is required}
# Native nodes retain the image's real nl2doca and reload settings.
# Always prepare from the original image config, never a software-modified copy.
# nl2doca cannot offload into a veth. Leave it explicitly STOPPED instead of
# reporting a waiting wrapper as healthy hardware. Keep native NVUE programs.
python3 - "$config" "${NICO_NATIVE_HOST_ROOT:-/host}/etc/nico-local-doca-on" <<'PY'
import configparser
import sys
import shlex
from pathlib import Path

path = sys.argv[1]
native = Path(sys.argv[2]).is_file()
# Supervisor permits duplicate sections (the HBN 3.4 image contains two
# decrypt-user-add sections). Preserve its last-value-wins merge semantics.
config = configparser.ConfigParser(interpolation=None, strict=False)
with open(path) as stream:
    config.read_file(stream)
sections = [name for name in config.sections()
            if name.replace(" ", "") == "program:nl2doca"]
if len(sections) != 1:
    sys.exit("expected one nl2doca supervisor program; inspect the HBN image version")
if not native:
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
if not native:
    config[reload_sections[0]]["command"] = "/usr/bin/supervisorctl stop nl2doca"
# ARM emulation can outlast the native helper's wait for the NVUE socket.
# Retry failure, not successful application; the native validator still bounds
# startup and rejects invalid configuration. Do not replace either program.
startup_sections = [name for name in config.sections()
                    if name.replace(" ", "") == "program:nvued-startup"]
if len(startup_sections) != 1:
    sys.exit("expected one NVUE startup program; inspect the HBN image version")
config[startup_sections[0]]["autorestart"] = "unexpected"
config[startup_sections[0]]["exitcodes"] = "0"
# The pinned HBN image ships a logrotate hook calling absent killall.
# Use rsyslog's own PID file, before starting the daemon on every container boot.
rsyslog_sections = [name for name in config.sections()
                   if name.replace(" ", "") == "program:rsyslog"]
if len(rsyslog_sections) != 1:
    sys.exit("expected one rsyslog program; inspect the HBN image version")
rotation = 's|killall -q -HUP rsyslogd|kill -HUP "$(cat /run/rsyslogd.pid)"|g'
config[rsyslog_sections[0]]["command"] = "/bin/sh -ec " + shlex.quote(
    "sed -i " + shlex.quote(rotation) +
    " /etc/logrotate.d/nvued; exec /usr/sbin/rsyslogd -n")
with open(path, "w") as stream:
    config.write(stream)
PY
