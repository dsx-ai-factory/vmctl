#!/bin/bash
set -euo pipefail

. /etc/vm/environment
: "${NICO_DPU_BOOTSTRAP_TOKEN:?NICO_DPU_BOOTSTRAP_TOKEN is required}"
export KUBECONFIG=/etc/nico-tower/kubeconfig.yaml
progress_file=/var/lib/nico-tower/progress
CURL=(curl --connect-timeout 5 --max-time 20)
core_credentials=

progress() {
  printf '%s\n' "$1" >"$progress_file"
}

forward_log=$(mktemp)
kubectl -n nico-rest port-forward service/keycloak 18082:8082 >"$forward_log" 2>&1 &
keycloak_forward=$!
kubectl -n nico-rest port-forward service/nico-rest-api 18388:8388 >>"$forward_log" 2>&1 &
rest_forward=$!
cleanup() {
  kill "$keycloak_forward" "$rest_forward" 2>/dev/null || true
  sleep 1
  kill -KILL "$keycloak_forward" "$rest_forward" 2>/dev/null || true
  rm -f "$forward_log"
  [ -z "$core_credentials" ] || rm -f "$core_credentials"
}
trap cleanup EXIT

for attempt in $(seq 1 60); do
  if "${CURL[@]}" -fsS -H 'Host: keycloak.nico-rest:8082' \
       http://127.0.0.1:18082/realms/nico/.well-known/openid-configuration >/dev/null 2>&1 &&
     "${CURL[@]}" -fsS http://127.0.0.1:18388/healthz >/dev/null 2>&1; then
    break
  fi
  [ "$attempt" -ne 60 ] || { cat "$forward_log" >&2; exit 1; }
  sleep 2
done

token=$("${CURL[@]}" -fsS -X POST \
  http://127.0.0.1:18082/realms/nico/protocol/openid-connect/token \
  -H 'Host: keycloak.nico-rest:8082' \
  -H 'Content-Type: application/x-www-form-urlencoded' \
  --data 'grant_type=client_credentials&client_id=ncx-service&client_secret=nico-local-secret' |
  jq -er .access_token)
api_root=http://127.0.0.1:18388/v2/org/ncx/nico

api() {
  method=$1
  path=$2
  body=${3:-}
  response=$(mktemp)
  if [ -n "$body" ]; then
    if ! status=$("${CURL[@]}" -sS -o "$response" -w '%{http_code}' -X "$method" \
      -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      --data "$body" "$api_root$path"); then
      printf 'NICo REST %s %s request failed\n' "$method" "$path" >&2
      cat "$response" >&2
      rm -f "$response"
      return 1
    fi
  else
    if ! status=$("${CURL[@]}" -sS -o "$response" -w '%{http_code}' -X "$method" \
      -H "Authorization: Bearer $token" "$api_root$path"); then
      printf 'NICo REST %s %s request failed\n' "$method" "$path" >&2
      cat "$response" >&2
      rm -f "$response"
      return 1
    fi
  fi
  if [ "$status" -lt 200 ] || [ "$status" -ge 300 ]; then
    printf 'NICo REST %s %s returned HTTP %s\n' "$method" "$path" "$status" >&2
    cat "$response" >&2
    rm -f "$response"
    return 1
  fi
  cat "$response"
  rm -f "$response"
}

progress looking-up-nico-site
sites=$(api GET '/site?pageSize=100')
site_id=$(jq -er '.[] | select(.name == "nico-e2e") | .id' <<<"$sites" | head -n1)

progress waiting-for-nico-site-registration
site_registered=false
deadline=$((SECONDS + 600))
while ((SECONDS < deadline)); do
  sites=$(api GET '/site?pageSize=100')
  site_status=$(jq -r --arg id "$site_id" \
    '.[] | select(.id == $id) | .status // empty' <<<"$sites" | head -n1)
  if [ "$site_status" = Registered ]; then
    site_registered=true
    break
  fi
  [ "$site_status" != Error ] || break
  sleep 5
done
[ "$site_registered" = true ] || {
  echo "timed out waiting for NICo site $site_id to become Registered (last status: ${site_status:-unavailable})" >&2
  exit 1
}

# Production operators declare incoming hardware before its BMC asks for a
# lease. The BMC pairs themselves then follow NICo DHCP and Site Explorer;
# tower never manufactures machine rows or associations.
site_root_password=${NICO_DPU_BOOTSTRAP_TOKEN:0:20}
credential=$(jq -nc --arg site "$site_id" --arg password "$site_root_password" \
  '{siteId:$site,kind:"SiteWideRoot",username:"root",password:$password}')
progress configuring-bmc-credential
api PUT /credential/bmc "$credential" >/dev/null

progress listing-expected-machines
expected=$(api GET "/expected-machine?siteId=$site_id&pageSize=100")
for number in 1 2; do
  case "$number" in
    1)
      host_bmc_mac=02:00:00:01:00:04
      chassis_serial=020000010004
      dpu_serial=MT020000010003
      ;;
    2)
      host_bmc_mac=02:00:00:02:00:04
      chassis_serial=020000020004
      dpu_serial=MT020000020003
      ;;
  esac
  if ! jq -e --arg mac "$host_bmc_mac" \
    'any(.[]; (.bmcMacAddress | ascii_downcase) == ($mac | ascii_downcase))' \
    <<<"$expected" >/dev/null; then
    request=$(jq -nc --arg site "$site_id" --arg mac "$host_bmc_mac" \
      --arg chassis "$chassis_serial" --arg dpu "$dpu_serial" --arg name "nico-host-$number" \
      '{siteId:$site,bmcMacAddress:$mac,defaultBmcUsername:"root",defaultBmcPassword:"factory_password",chassisSerialNumber:$chassis,fallbackDPUSerialNumbers:[$dpu],name:$name,description:"QEMU NICo managed-host acceptance",isDpfEnabled:false}')
    progress "registering-expected-machine-$number"
    api POST /expected-machine "$request" >/dev/null
  fi
done

# The DPU guests perform the production bootstrap path themselves. Their
# admin NICs receive Core-owned addresses through NICo DHCP, and NICo PXE
# resolves those source addresses into the BMC-discovered interface IDs and
# serves the bootstrap CA. Tower only observes the resulting real-agent state.
progress waiting-for-dpu-pxe-bootstrap-and-self-enrollment
dpu_ips=(10.120.0.21 10.120.0.22)
dpu_ids=("" "")
dpu_serials=("" "")
dpu_statuses=("" "")
failed_polls=(0 0)
agents_active=false
failed_agent=
deadline=$((SECONDS + 900))
while ((SECONDS < deadline)); do
  for index in 0 1; do
    [ -z "${dpu_ids[$index]}" ] || continue
    status=$(curl --connect-timeout 2 --max-time 5 -kfsS \
      -H "Authorization: Bearer $NICO_DPU_BOOTSTRAP_TOKEN" \
      "https://${dpu_ips[$index]}:8765/v1/status" 2>/dev/null || true)
    dpu_statuses[$index]=$status
    machine_id=$(jq -r '.agent.machine_id // empty' <<<"$status" 2>/dev/null || true)
    if [ "$(jq -r '.agent.enrolled and .agent.active' <<<"$status" 2>/dev/null || true)" = true ] &&
       [ -n "$machine_id" ] &&
       [ -n "$(jq -r '.agent.discovery_serial // empty' <<<"$status" 2>/dev/null || true)" ]; then
      dpu_ids[$index]=$machine_id
      dpu_serials[$index]=$(jq -r '.agent.discovery_serial' <<<"$status")
      continue
    fi
    if [ "$(jq -r '.agent.service_result // empty' <<<"$status" 2>/dev/null || true)" = exit-code ]; then
      failed_polls[$index]=$((failed_polls[$index] + 1))
      if [ "${failed_polls[$index]}" -ge 15 ]; then
        failed_agent=$index
        break 2
      fi
    else
      failed_polls[$index]=0
    fi
  done
  if [ -n "${dpu_ids[0]}" ] && [ -n "${dpu_ids[1]}" ] &&
     [ "${dpu_ids[0]}" != "${dpu_ids[1]}" ]; then
    agents_active=true
    break
  fi
  sleep 2
done
[ "$agents_active" = true ] || {
  diagnostic=$(mktemp)
  if [ -n "$failed_agent" ]; then
    echo "DPU agent $((failed_agent + 1)) repeatedly exited during self-enrollment" >"$diagnostic"
  else
    echo "timed out waiting for both DPU agents to bootstrap through NICo DHCP/PXE" >"$diagnostic"
  fi
  for index in 0 1; do
    status=${dpu_statuses[$index]}
    if jq -e . <<<"$status" >/dev/null 2>&1; then
      jq -r --arg number "$((index + 1))" '
        "ERROR: DPU \($number) bootstrap: \(.agent.bootstrap_pending // "complete")",
        "ERROR: DPU \($number) service: enrolled=\(.agent.enrolled) active=\(.agent.active) state=\(.agent.service_activestate)/\(.agent.service_substate) result=\(.agent.service_result) exit=\(.agent.service_execmaincode):\(.agent.service_execmainstatus) restarts=\(.agent.service_nrestarts)",
        ((.agent.recent_log // "") | split("\n")[] | "ERROR: DPU \($number) log: " + .)' \
        <<<"$status" >>"$diagnostic"
    else
      echo "ERROR: DPU $((index + 1)) status endpoint was unavailable" >>"$diagnostic"
    fi
  done
  cp "$diagnostic" /var/lib/nico-tower/failed
  cat "$diagnostic" >&2
  rm -f "$diagnostic"
  exit 1
}

# Before scout runs, the ordinary REST machine inventory intentionally omits
# predicted hosts. Core's authenticated operator inventory includes them and is
# the supported way to inspect the association that Site Explorer owns. Read
# the generated lab credential inside the cluster, then prove both directions:
# each BMC-discovered host names its DPU and each enrolled DPU names that host.
progress verifying-site-explorer-dpu-associations
core_admin_password=$(kubectl -n nico-system get secret nico-api-web-basic-auth \
  -o jsonpath='{.data.password}' | base64 -d)
[ -n "$core_admin_password" ] || {
  echo "NICo Core admin password secret was empty" >&2
  exit 1
}
core_basic_auth=$(printf 'admin:%s' "$core_admin_password" | base64 | tr -d '\n')
unset core_admin_password
core_credentials=$(mktemp)
chmod 0600 "$core_credentials"
printf 'header = "Authorization: Basic %s"\n' "$core_basic_auth" >"$core_credentials"
unset core_basic_auth

associations_ready=false
host_1=
host_2=
host_1_bmc_ip=
host_2_bmc_ip=
core_machines='{"machines":[]}'
deadline=$((SECONDS + 900))
while ((SECONDS < deadline)); do
  if core_machines=$("${CURL[@]}" -kfsS --config "$core_credentials" \
      https://10.120.0.176/admin/machine.json 2>/dev/null); then
    host_1=$(jq -r --arg mac 02:00:00:01:00:04 --arg dpu "${dpu_ids[0]}" '
      .machines[] |
      select(.machine_type == 2) |
      select(((.bmc_info.mac // "") | ascii_downcase) == ($mac | ascii_downcase)) |
      select((.associated_dpu_machine_ids // []) | index($dpu)) |
      .id' <<<"$core_machines" | head -n1)
    host_2=$(jq -r --arg mac 02:00:00:02:00:04 --arg dpu "${dpu_ids[1]}" '
      .machines[] |
      select(.machine_type == 2) |
      select(((.bmc_info.mac // "") | ascii_downcase) == ($mac | ascii_downcase)) |
      select((.associated_dpu_machine_ids // []) | index($dpu)) |
      .id' <<<"$core_machines" | head -n1)
    host_1_bmc_ip=$(jq -r --arg id "$host_1" \
      '.machines[] | select(.id == $id) | .bmc_info.ip // empty' \
      <<<"$core_machines" | head -n1)
    host_2_bmc_ip=$(jq -r --arg id "$host_2" \
      '.machines[] | select(.id == $id) | .bmc_info.ip // empty' \
      <<<"$core_machines" | head -n1)
    dpu_1_host=$(jq -r --arg id "${dpu_ids[0]}" '
      .machines[] | select(.id == $id and .machine_type == 1) |
      .associated_host_machine_id // empty' <<<"$core_machines" | head -n1)
    dpu_2_host=$(jq -r --arg id "${dpu_ids[1]}" '
      .machines[] | select(.id == $id and .machine_type == 1) |
      .associated_host_machine_id // empty' <<<"$core_machines" | head -n1)
    dpu_1_serial=$(jq -r --arg id "${dpu_ids[0]}" '
      .machines[] | select(.id == $id) |
      .discovery_info.dmi_data.product_serial // empty' <<<"$core_machines" | head -n1)
    dpu_2_serial=$(jq -r --arg id "${dpu_ids[1]}" '
      .machines[] | select(.id == $id) |
      .discovery_info.dmi_data.product_serial // empty' <<<"$core_machines" | head -n1)
    if [ -n "$host_1" ] && [ -n "$host_2" ] && [ "$host_1" != "$host_2" ] &&
       [ -n "$host_1_bmc_ip" ] && [ -n "$host_2_bmc_ip" ] &&
       [ "$dpu_1_host" = "$host_1" ] && [ "$dpu_2_host" = "$host_2" ] &&
       [ "$dpu_1_serial" = "${dpu_serials[0]}" ] &&
       [ "$dpu_2_serial" = "${dpu_serials[1]}" ]; then
      associations_ready=true
      break
    fi
  fi
  sleep 5
done
[ "$associations_ready" = true ] || {
  echo "timed out waiting for Site Explorer's bidirectional host/DPU associations" >&2
  jq '[.machines[] | select(.machine_type == 1 or .machine_type == 2) |
    {id,machine_type,associated_host_machine_id,associated_dpu_machine_ids,
     bmc_info,product_serial:.discovery_info.dmi_data.product_serial}]' \
    <<<"$core_machines" >&2
  exit 1
}

install -d -m 0700 /var/lib/nico-tower
jq -n --arg host_1 "$host_1" --arg host_2 "$host_2" \
  --arg dpu_1 "${dpu_ids[0]}" --arg dpu_2 "${dpu_ids[1]}" \
  --arg host_1_bmc_ip "$host_1_bmc_ip" --arg host_2_bmc_ip "$host_2_bmc_ip" \
  --arg dpu_1_serial "${dpu_serials[0]}" --arg dpu_2_serial "${dpu_serials[1]}" \
  '{host_1:$host_1,host_2:$host_2,dpu_1:$dpu_1,dpu_2:$dpu_2,host_1_bmc_ip:$host_1_bmc_ip,host_2_bmc_ip:$host_2_bmc_ip,dpu_1_serial:$dpu_1_serial,dpu_2_serial:$dpu_2_serial}' \
  >/var/lib/nico-tower/dpu-agents.json
chmod 0600 /var/lib/nico-tower/dpu-agents.json
echo "two real forge-dpu-agent instances self-registered and matched BMC-discovered hosts"
