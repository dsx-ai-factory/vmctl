#!/bin/sh
set -eu

unit=nico-local-vm-power-controller.service
if systemctl --user is-active --quiet "$unit"; then
  systemctl --user stop "$unit"
  echo "stopped $unit"
fi
systemctl --user reset-failed "$unit" >/dev/null 2>&1 || true
