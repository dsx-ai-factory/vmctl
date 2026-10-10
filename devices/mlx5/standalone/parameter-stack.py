#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Write an acceptance stack beside its source to preserve relative paths."""
import sys
import yaml

source, destination, count, enabled, mode = sys.argv[1:]
if not count.isdecimal() or not 0 <= int(count) <= 32:
    raise SystemExit("num_vfs must be between 0 and 32")
if enabled not in ("true", "false") or mode not in ("zero-trust", "trusted-host"):
    raise SystemExit("invalid SR-IOV or privilege parameter")
with open(source) as stream:
    stack = yaml.safe_load(stream)
parameters = stack["devices"]["nic"].setdefault("parameters", {})
parameters.update(num_vfs=count, sriov_enabled=enabled, privilege_mode=mode)
with open(destination, "w") as stream:
    yaml.safe_dump(stack, stream, sort_keys=False)
