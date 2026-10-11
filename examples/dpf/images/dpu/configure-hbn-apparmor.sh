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
# HBN rsyslog rotates NVUE logs synchronously at 1 MiB. If rotation is denied,
# logging stalls and the startup validator kills HBN after ten minutes because
# it never observes the successful startup message. Keep helpers confined under
# rsyslog's profile; do not use an unconfined execution transition.
profile=usr.sbin.rsyslogd
if [ -f "$directory/$profile" ]; then
  grep -Eq "include.*<local/$profile>" "$directory/$profile" || {
    echo "rsyslog AppArmor profile lacks its local include: $directory/$profile" >&2
    exit 1
  }
  install -d -m 0755 "$directory/local"
  override="$directory/local/$profile"
  while IFS= read -r rule; do
    if [ ! -f "$override" ] || ! grep -Fqx "$rule" "$override"; then
      printf '%s\n' "$rule" >> "$override"
    fi
  done <<'RULES'
# NICo-local HBN log rotation, inherited confinement.
signal (receive) peer=unconfined,
signal (receive) peer=runc,
signal (send, receive) peer=rsyslogd,
/{usr/,}sbin/rotate_now rix,
/{usr/,}sbin/logrotate rix,
/{usr/,}bin/{sh,dash,bash,cat,logger,gzip} rix,
/etc/logrotate.conf rk,
/etc/logrotate.d/ r,
/etc/logrotate.d/** rk,
/var/lib/logrotate/ rw,
/var/lib/logrotate/** rwk,
/var/log/** rwk,
@{PROC}/ r,
@{PROC}/[0-9]*/{stat,status,comm,cmdline} r,
RULES
fi
