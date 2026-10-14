#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

work_root=$(mktemp -d "${TMPDIR:-/tmp}/vm-l1-shell-retry.XXXXXX")
readonly work_root
cleanup() {
  rm -rf -- "$work_root"
}
trap cleanup EXIT

sleep_count=0
clock_seconds=0
l1_now_seconds() {
  printf '%d\n' "$clock_seconds"
}
sleep() {
  local duration=$1
  sleep_count=$((sleep_count + 1))
  clock_seconds=$((clock_seconds + duration))
}

attempt_count=0
disconnect_once() {
  attempt_count=$((attempt_count + 1))
  if [[ "$attempt_count" == 1 ]]; then
    return 255
  fi
}

readonly success_stderr="$work_root/success.stderr"
if ! retry_vm_shell_on_disconnect disconnect_once 2>"$success_stderr"; then
  printf 'L1 vm shell retry did not recover from a transient disconnect.\n' >&2
  exit 1
fi
if [[ "$attempt_count" != 2 || "$sleep_count" != 1 ]]; then
  printf 'L1 vm shell transient disconnect used unexpected retry counts.\n' >&2
  printf '  attempts: %d\n  delays: %d\n' "$attempt_count" "$sleep_count" >&2
  exit 1
fi
if [[ "$(<"$success_stderr")" != \
    'vm shell disconnected with status 255; retrying attempt 2 of 10' ]]; then
  printf 'L1 vm shell transient disconnect emitted an unexpected warning.\n' >&2
  exit 1
fi

attempt_count=0
sleep_count=0
disconnect_forever() {
  attempt_count=$((attempt_count + 1))
  return 255
}

readonly failure_stderr="$work_root/failure.stderr"
set +e
retry_vm_shell_on_disconnect disconnect_forever 2>"$failure_stderr"
status=$?
set -e
if [[ "$status" != 255 ]]; then
  printf 'L1 vm shell persistent disconnect returned %d; expected 255.\n' \
    "$status" >&2
  exit 1
fi
if [[ "$attempt_count" != "$L1_VM_SHELL_MAX_ATTEMPTS" \
    || "$sleep_count" != "$((L1_VM_SHELL_MAX_ATTEMPTS - 1))" ]]; then
  printf 'L1 vm shell persistent disconnect used unexpected retry counts.\n' >&2
  printf '  attempts: %d\n  delays: %d\n' "$attempt_count" "$sleep_count" >&2
  exit 1
fi

attempt_count=0
sleep_count=0
ordinary_failure() {
  attempt_count=$((attempt_count + 1))
  return 42
}

readonly ordinary_stderr="$work_root/ordinary.stderr"
set +e
retry_vm_shell_on_disconnect ordinary_failure 2>"$ordinary_stderr"
status=$?
set -e
if [[ "$status" != 42 || "$attempt_count" != 1 || "$sleep_count" != 0 ]]; then
  printf 'L1 vm shell ordinary failure was unexpectedly retried.\n' >&2
  exit 1
fi
if [[ -s "$ordinary_stderr" ]]; then
  printf 'L1 vm shell ordinary failure emitted a retry warning.\n' >&2
  exit 1
fi

readonly staged_source="$work_root/vm"
readonly staged_directory="$work_root/installed"
install -d "$staged_directory"
printf 'candidate-vm-binary\n' >"$staged_source"
stage_vm() {
  if [[ "$#" != 11 || "${*:1:8}" != '--state-dir /state shell l1 -- sudo sh -ceu' \
      || "${10}" != -- || "${11}" != /usr/local/bin ]]; then
    printf 'L1 candidate binary was not staged at the system executable path.\n' >&2
    return 1
  fi
  # SSH can hand the guest a socket as stdin. Opening /dev/stdin again fails
  # for that descriptor; execute the actual guest script with a socket here.
  python3 -c '
import socket
import subprocess
import sys
sender, receiver = socket.socketpair()
try:
    sender.sendall(sys.stdin.buffer.read())
    sender.shutdown(socket.SHUT_WR)
    result = subprocess.run(["sh", "-ceu", sys.argv[1], "--", sys.argv[2]], stdin=receiver)
finally:
    sender.close()
    receiver.close()
sys.exit(result.returncode)
' "${9}" "$staged_directory"
}
if ! stage_l1_vm_binary stage_vm /state "$staged_source"; then
  printf 'L1 candidate binary staging failed.\n' >&2
  exit 1
fi
if ! cmp -s "$staged_source" "$staged_directory/vm" \
    || [[ "$(stat -c '%a' "$staged_directory/vm")" != 755 ]]; then
  printf 'L1 candidate binary staging changed its payload or executable mode.\n' >&2
  exit 1
fi
if compgen -G "$staged_directory/.vm.*" >/dev/null; then
  printf 'L1 candidate binary staging leaked its temporary file.\n' >&2
  exit 1
fi

readonly host_setup_events="$work_root/host-setup-events"
host_setup_vm() {
  printf '%s\n' "$*" >>"$host_setup_events"
  case " $* " in
    *' systemd-run '*) return 255 ;;
    *' systemctl show '*)
      printf '%s\n' \
        'LoadState=loaded' \
        'ActiveState=active' \
        'SubState=exited' \
        'Result=success' \
        'ExecMainStatus=0'
      ;;
    *' systemctl stop '*) ;;
    *) return 99 ;;
  esac
}

readonly host_setup_stderr="$work_root/host-setup.stderr"
if ! run_l1_host_setup host_setup_vm /state \
    /usr/local/bin/vm host setup --apply --user-id 1000 \
    2>"$host_setup_stderr"; then
  printf 'L1 host setup did not recover by observing its ambiguous start.\n' >&2
  exit 1
fi
if [[ "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl show ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl stop ' "$host_setup_events")" != 1 ]]; then
  printf 'L1 host setup replayed a mutation or used unexpected observation calls.\n' >&2
  exit 1
fi
if grep -Fq -- ' --collect ' "$host_setup_events"; then
  printf 'L1 host setup collected its transient unit before observation.\n' >&2
  exit 1
fi
if [[ "$(<"$host_setup_stderr")" != \
    'vm shell disconnected while starting L1 host setup; observing vm-l1-host-setup.service without replaying the command' ]]; then
  printf 'L1 host setup ambiguous start emitted an unexpected warning.\n' >&2
  exit 1
fi

: >"$host_setup_events"
host_setup_dbus_disconnect_vm() {
  printf '%s\n' "$*" >>"$host_setup_events"
  case " $* " in
    *' systemd-run '*) return 1 ;;
    *' systemctl show '*)
      printf '%s\n' \
        'LoadState=loaded' \
        'ActiveState=active' \
        'SubState=exited' \
        'Result=success' \
        'ExecMainStatus=0'
      ;;
    *' systemctl stop '*) ;;
    *) return 99 ;;
  esac
}

readonly dbus_disconnect_stderr="$work_root/host-setup-dbus-disconnect.stderr"
if ! run_l1_host_setup host_setup_dbus_disconnect_vm /state \
    /usr/local/bin/vm host setup --apply --user-id 1000 \
    2>"$dbus_disconnect_stderr"; then
  printf 'L1 host setup did not recover from a D-Bus start disconnect.\n' >&2
  exit 1
fi
if [[ "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl show ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl stop ' "$host_setup_events")" != 1 ]]; then
  printf 'L1 host setup replayed after a D-Bus start disconnect.\n' >&2
  exit 1
fi
if [[ "$(<"$dbus_disconnect_stderr")" != \
    'L1 host setup start returned status 1; observing vm-l1-host-setup.service without replaying the command' ]]; then
  printf 'L1 host setup D-Bus disconnect emitted an unexpected warning.\n' >&2
  exit 1
fi

: >"$host_setup_events"
host_setup_failure_vm() {
  printf '%s\n' "$*" >>"$host_setup_events"
  case " $* " in
    *' systemd-run '*) return 1 ;;
    *' systemctl show '*)
      printf '%s\n' \
        'LoadState=loaded' \
        'ActiveState=failed' \
        'SubState=failed' \
        'Result=exit-code' \
        'ExecMainStatus=203'
      ;;
    *' journalctl '*) printf 'Permission denied\n' ;;
    *' systemctl reset-failed '*) ;;
    *) return 99 ;;
  esac
}

readonly host_setup_failure_stderr="$work_root/host-setup-failure.stderr"
set +e
run_l1_host_setup host_setup_failure_vm /state \
  /usr/local/bin/vm host setup --apply --skip-deps --user-id 1000 \
  2>"$host_setup_failure_stderr"
status=$?
set -e
if [[ "$status" != 1 \
    || "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl show ' "$host_setup_events")" != 1 \
    || "$(grep -c ' journalctl ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl reset-failed ' "$host_setup_events")" != 1 ]]; then
  printf 'L1 failed host setup did not retain, diagnose, and clean its unit.\n' >&2
  exit 1
fi
readonly expected_host_setup_failure=$'L1 host setup start returned status 1; observing vm-l1-host-setup.service without replaying the command\nL1 host setup unit failed.\n  unit: vm-l1-host-setup.service\n  active state: failed\n  substate: failed\n  result: exit-code\n  exit status: 203\nPermission denied'
if [[ "$(<"$host_setup_failure_stderr")" != "$expected_host_setup_failure" ]]; then
  printf 'L1 failed host setup emitted unexpected diagnostics.\n' >&2
  exit 1
fi

: >"$host_setup_events"
sleep_count=0
host_setup_observation_vm() {
  printf '%s\n' "$*" >>"$host_setup_events"
  case " $* " in
    *' systemd-run '*) ;;
    *' systemctl show '*)
      if [[ "$(grep -c ' systemctl show ' "$host_setup_events")" -le 12 ]]; then
        return 255
      fi
      printf '%s\n' \
        'LoadState=loaded' \
        'ActiveState=active' \
        'SubState=exited' \
        'Result=success' \
        'ExecMainStatus=0'
      ;;
    *' systemctl stop '*) ;;
    *) return 99 ;;
  esac
}

readonly observation_stderr="$work_root/host-setup-observation.stderr"
if ! run_l1_host_setup host_setup_observation_vm /state \
    /usr/local/bin/vm host setup --apply --user-id 1000 \
    2>"$observation_stderr"; then
  printf 'L1 host setup did not recover from a read-only observation disconnect.\n' >&2
  exit 1
fi
if [[ "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl show ' "$host_setup_events")" != 13 \
    || "$(grep -c ' systemctl stop ' "$host_setup_events")" != 1 ]]; then
  printf 'L1 host setup observation retry used unexpected command counts.\n' >&2
  exit 1
fi
mapfile -t observation_warnings <"$observation_stderr"
if [[ "${#observation_warnings[@]}" != 12 \
    || "${observation_warnings[0]}" != \
      'vm shell disconnected with status 255 while observing L1 host setup; retrying attempt 2 before the 496-second deadline' \
    || "${observation_warnings[11]}" != \
      'vm shell disconnected with status 255 while observing L1 host setup; retrying attempt 13 before the 496-second deadline' ]]; then
  printf 'L1 host setup observation retry emitted an unexpected warning.\n' >&2
  exit 1
fi

: >"$host_setup_events"
sleep_count=0
clock_seconds=0
host_setup_timeout_vm() {
  printf '%s\n' "$*" >>"$host_setup_events"
  case " $* " in
    *' systemd-run '*) ;;
    *' systemctl show '*) return 255 ;;
    *) return 99 ;;
  esac
}

readonly timeout_stderr="$work_root/host-setup-timeout.stderr"
set +e
run_l1_host_setup host_setup_timeout_vm /state \
  /usr/local/bin/vm host setup --apply --user-id 1000 \
  2>"$timeout_stderr"
status=$?
set -e
if [[ "$status" != 124 ]]; then
  printf 'L1 host setup deadline returned %d; expected 124.\n' "$status" >&2
  exit 1
fi
expected_observations=$((
  L1_HOST_SETUP_TIMEOUT_SECONDS / L1_VM_SHELL_RETRY_DELAY_SECONDS + 1
))
if [[ "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(grep -c ' systemctl show ' "$host_setup_events")" \
      != "$expected_observations" \
    || "$sleep_count" != "$((expected_observations - 1))" ]]; then
  printf 'L1 host setup deadline used unexpected command counts.\n' >&2
  exit 1
fi
if [[ "$(tail -n 2 "$timeout_stderr")" != \
    $'L1 host setup did not finish within 496 seconds.\n  unit: vm-l1-host-setup.service' ]]; then
  printf 'L1 host setup deadline emitted an unexpected error.\n' >&2
  exit 1
fi

# Native compilation gets a longer observation deadline, without replaying setup.
: >"$host_setup_events"
sleep_count=0
clock_seconds=0
sleep() {
  sleep_count=$((sleep_count + 1))
  clock_seconds=$((clock_seconds + 600))
}
if run_l1_host_setup host_setup_timeout_vm /state \
    /usr/local/bin/vm host setup --apply --native-devices --user-id 1000 \
    2>"$timeout_stderr"; then
  printf 'Native setup unexpectedly ignored its deadline.\n' >&2
  exit 1
else
  status=$?
fi
if [[ "$status" != 124 || "$clock_seconds" != 5400 \
    || "$(grep -c ' systemd-run ' "$host_setup_events")" != 1 \
    || "$(tail -n 2 "$timeout_stderr")" != \
      $'L1 host setup did not finish within 5400 seconds.\n  unit: vm-l1-host-setup.service' ]]; then
  printf 'Native setup did not enforce its extended deadline.\n' >&2
  exit 1
fi

# Test the orchestration independently of a real guest or hypervisor.
(
  calls=()
  fail_first=false
  run_l1_host_setup() {
    calls+=("$*")
    if [[ "$fail_first" == true ]]; then
      return 42
    fi
  }
  for base in debian-13 ubuntu-24.04; do
    calls=()
    run_l1_native_setup fake-vm /state "$base"
    if [[ "${#calls[@]}" != 2 \
        || "${calls[0]}" != 'fake-vm /state /usr/local/bin/vm host setup --apply --user-id 1000 --native-devices' \
        || "${calls[1]}" != "${calls[0]} --skip-deps" ]]; then
      printf 'Native setup did not install and reapply on %s.\n' "$base" >&2
      exit 1
    fi
  done
  calls=()
  for base in ubuntu-22.04 ubuntu-26.04 rocky-10.2; do
    run_l1_native_setup fake-vm /state "$base"
  done
  if [[ "${#calls[@]}" != 0 ]]; then
    printf 'Native setup ran outside its selected OS matrix.\n' >&2
    exit 1
  fi
  fail_first=true
  if run_l1_native_setup fake-vm /state debian-13; then
    printf 'Native setup ignored installation failure.\n' >&2
    exit 1
  else
    status=$?
  fi
  if [[ "$status" != 42 || "${#calls[@]}" != 1 ]]; then
    printf 'Native setup did not preserve failure or skip reapplication.\n' >&2
    exit 1
  fi
)

printf 'L1 vm shell disconnect retry check passed.\n'
