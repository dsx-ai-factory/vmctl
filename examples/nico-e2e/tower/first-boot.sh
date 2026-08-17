#!/bin/sh
set -eu

state_dir=/var/lib/nico-tower
install -d -m 0700 "$state_dir"
log_file=$state_dir/deploy.log
rm -f "$state_dir/ready" "$state_dir/failed" "$state_dir/progress" "$log_file"

failed() {
  status=$?
  stage=$(cat "$state_dir/progress" 2>/dev/null || printf '%s' unknown)
  detail=$(tail -n 1000 "$log_file" 2>/dev/null |
    awk 'BEGIN { IGNORECASE = 1 }
      /error|failed|failure|timed out|timeout|unavailable|crashloop|back-off/ {
        line = $0
        gsub(/[[:space:]]+/, " ", line)
        matches[++count] = line
      }
      END {
        start = count > 4 ? count - 3 : 1
        for (index = start; index <= count; index++) {
          printf "%s%s", index == start ? "" : " | ", matches[index]
        }
      }')
  if [ -z "$detail" ]; then
    detail=$(tail -n 12 "$log_file" 2>/dev/null |
      awk 'NF { line = $0; gsub(/[[:space:]]+/, " ", line); lines[++count] = line }
        END { for (index = 1; index <= count; index++) printf "%s%s", index == 1 ? "" : " | ", lines[index] }')
  fi
  detail=$(printf '%.450s' "$detail")
  {
    printf '%s\n' "NICo tower deployment failed during $stage (status $status)"
    [ -z "$detail" ] || printf 'last output: %s\n' "$detail"
  } >"$state_dir/failed"
  exit "$status"
}
trap failed EXIT

. /etc/vm/environment
: "${NICO_TOWER_TOKEN:?NICO_TOWER_TOKEN is required}"
: "${NICO_IMAGE_REGISTRY:?NICO_IMAGE_REGISTRY is required}"
: "${NICO_CORE_IMAGE_TAG:?NICO_CORE_IMAGE_TAG is required}"
: "${NICO_REST_IMAGE_TAG:?NICO_REST_IMAGE_TAG is required}"
: "${NICO_DPU_BOOTSTRAP_TOKEN:?NICO_DPU_BOOTSTRAP_TOKEN is required}"

printf '%s\n' starting >"$state_dir/progress"
/opt/nico/bin/deploy >"$log_file" 2>&1
printf '%s\n' \
  "two BMC-discovered hosts associated with self-enrolled real forge-dpu-agent instances; PXE/scout is the next tier" \
  >"$state_dir/ready"
trap - EXIT
