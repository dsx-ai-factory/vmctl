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

# Ubuntu's host rsyslog profile also attaches to HBN's rsyslog. Its NVUE
# outchannel stops logging at 1 MiB unless the vendor rotation helper can run.
# Keep the helper confined, and allow its HUP plus the supervisor's shutdown.
daemon=usr.sbin.rsyslogd
if [ -f "$directory/$daemon" ]; then
  grep -Eq "include.*<local/$daemon>" "$directory/$daemon" || {
    echo "rsyslog AppArmor profile lacks its local include: $directory/$daemon" >&2
    exit 1
  }
  install -d -m 0755 "$directory/local"
  override="$directory/local/$daemon"
  rule='include if exists <local/nico-hbn-logrotate>'
  if [ ! -f "$override" ] || ! grep -Fqx "$rule" "$override"; then
    printf '\n%s\n' "$rule" >> "$override"
  fi
  cat > "$directory/local/nico-hbn-logrotate" <<'POLICY'
# NICo-local HBN log rotation.
signal (receive) set=(term) peer=runc,
signal (receive) set=(hup) peer=rsyslogd//hbn-logrotate,
/usr/sbin/rotate_now Cx -> hbn-logrotate,
profile hbn-logrotate {
  include <abstractions/base>
  /dev/log rw,
  /usr/sbin/rotate_now r,
  /usr/bin/{dash,logger,pkill,gzip} rix,
  /usr/sbin/logrotate rix,
  /etc/logrotate.d/nvued rk,
  /var/log/hbn/ rw,
  /var/log/hbn/{nvued,nv-cli,nv-api}.log* rw,
  /var/lib/logrotate/ rw,
  /var/lib/logrotate/status* rwk,
  @{PROC}/ r,
  @{PROC}/@{pid}/{stat,cmdline} r,
  signal (send) set=(hup) peer=rsyslogd,
}
POLICY
fi
