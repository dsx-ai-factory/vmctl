#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=lib.sh
. "$SCRIPT_DIR/lib.sh"

action=${1:-}
case "$action" in
  build|push|build-push) ;;
  *)
    printf 'Usage: %s build|push|build-push\n' "$0" >&2
    exit 2
    ;;
esac

if [[ "${VM_INTEGRATION_CONTAINER:-}" != 1 ]]; then
  require_command docker
  run_in_launcher "$REPOSITORY_DIR/integration/scripts/build.sh" "$action"
fi

require_file "$REPOSITORY_DIR/build/bin/vm"
validate_selection

readonly VM_BINARY="$REPOSITORY_DIR/build/bin/vm"
readonly BUILD_ROOT="$INTEGRATION_DIR/.work/build"
readonly STATE_DIR="$BUILD_ROOT/state"
install -d -m 0700 "$BUILD_ROOT" "$STATE_DIR"

start_vm_daemon "$VM_BINARY" "$BUILD_ROOT/vm-daemon.log"
trap stop_vm_daemon EXIT

mapfile -t bases < <(integration_bases)
for base in "${bases[@]}"; do
  local_tag=$(local_l1_tag "$base")
  if [[ "$action" == build || "$action" == build-push ]]; then
    printf 'Building %s from %s\n' "$local_tag" "$INTEGRATION_DIR/bases/$base"
    "$VM_BINARY" --state-dir "$STATE_DIR" build \
      -t "$local_tag" "$INTEGRATION_DIR/bases/$base"
  fi
  if [[ "$action" == push || "$action" == build-push ]]; then
    remote_reference=$(remote_l1_reference "$base")
    printf 'Pushing %s to %s\n' "$local_tag" "$remote_reference"
    "$VM_BINARY" --state-dir "$STATE_DIR" image push \
      "$local_tag" "$remote_reference"
  fi
done
