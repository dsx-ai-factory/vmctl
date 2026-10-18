#!/bin/sh
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -eu

# Automatic updates can still hold the archive lock after provisioning finishes.
# Retry that contention for at most five minutes of waiting, never bypass the lock.
attempt=1
while :; do
  if output=$(LC_ALL=C apt-get clean 2>&1); then
    if [ -n "$output" ]; then
      printf '%s\n' "$output"
    fi
    exit 0
  else
    status=$?
  fi
  printf '%s\n' "$output" >&2
  case "$status:$output" in
    100:*"Could not get lock /var/cache/apt/archives/lock. It is held by process "*) ;;
    *) exit "$status" ;;
  esac
  if [ "$attempt" -ge 61 ]; then
    echo "APT cache cleanup failed after 61 attempts" >&2
    exit "$status"
  fi
  echo "warning: APT cache is locked (attempt $attempt/61); retrying in 5s" >&2
  sleep 5
  attempt=$((attempt + 1))
done
