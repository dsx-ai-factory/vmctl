#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -eu
# Privileged containerd HBN processes may carry the named "runc (unconfined)"
# profile until FRR's executable profiles attach. AppArmor matches that peer as
# runc, not unconfined. Permit either supervisor/runtime label to reload FRR, without
# unloading AppArmor or disabling the guest's other FRR policy rules.
directory=${1:-/etc/apparmor.d}
for daemon in bgpd staticd bfdd; do
  [ -f "$directory/$daemon" ] || continue
  grep -Eq "include.*<local/$daemon>" "$directory/$daemon" || {
    echo "FRR AppArmor profile lacks its local include: $directory/$daemon" >&2
    exit 1
  }
  install -d -m 0755 "$directory/local"
  override="$directory/local/$daemon"
  for peer in unconfined runc; do
    rule="signal (receive) peer=$peer,"
    if [ ! -f "$override" ] || ! grep -Fqx "$rule" "$override"; then
      printf '\n# NICo-local native HBN supervisor/runtime signals.\n%s\n' "$rule" >> "$override"
    fi
  done
done
