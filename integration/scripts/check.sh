#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/check.sh"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
validate_selection

if [[ "$(id -u)" == 0 ]]; then
  printf 'Launcher process unexpectedly runs as root.\n' >&2
  exit 1
fi

while IFS= read -r script; do
  bash -n "$script"
done < <(find "$INTEGRATION_DIR" -type f -name '*.sh' -print | sort)

validation_state="$INTEGRATION_DIR/.work/check/state"
validation_root="$INTEGRATION_DIR/.work/check"
install -d -m 0700 "$validation_root" "$validation_state"
start_vm_daemon "$REPOSITORY_DIR/build/bin/vm" "$validation_root/vm-daemon.log"
trap stop_vm_daemon EXIT
mapfile -t bases < <(integration_bases)
mapfile -t tests < <(integration_tests)
for base in "${bases[@]}"; do
  "$REPOSITORY_DIR/build/bin/vm" --state-dir "$validation_state" \
    stack validate -f "$INTEGRATION_DIR/bases/$base/vm.yaml"
done
for test in "${tests[@]}"; do
  while IFS= read -r stack_file; do
    "$REPOSITORY_DIR/build/bin/vm" --state-dir "$validation_state" \
      stack validate -f "$stack_file"
  done < <(find "$INTEGRATION_DIR/tests/$test" -maxdepth 1 \
    -type f -name '*.yaml' -print | sort)
done

printf 'Integration harness validation passed as uid %s.\n' "$(id -u)"
