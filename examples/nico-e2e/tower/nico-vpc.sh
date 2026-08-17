#!/bin/bash
set -euo pipefail

. /etc/vm/environment
: "${NICO_DPU_BOOTSTRAP_TOKEN:?NICO_DPU_BOOTSTRAP_TOKEN is required}"

action=${1:-apply}
case "$action" in apply|delete|status) ;; *) echo "usage: $0 [apply|delete|status]" >&2; exit 2 ;; esac

export KUBECONFIG=/etc/nico-tower/kubeconfig.yaml
state_dir=/var/lib/nico-tower
state_file=$state_dir/vpc.json
install -d -m 0700 "$state_dir"
exec 9>"$state_dir/vpc.lock"
flock 9

forward_log=$(mktemp)
kubectl -n nico-rest port-forward service/keycloak 18082:8082 >"$forward_log" 2>&1 &
keycloak_forward=$!
kubectl -n nico-rest port-forward service/nico-rest-api 18388:8388 >>"$forward_log" 2>&1 &
rest_forward=$!
cleanup() {
  kill "$keycloak_forward" "$rest_forward" 2>/dev/null || true
  wait "$keycloak_forward" "$rest_forward" 2>/dev/null || true
  rm -f "$forward_log"
}
trap cleanup EXIT

for attempt in $(seq 1 60); do
  if curl -fsS -H 'Host: keycloak.nico-rest:8082' \
     http://127.0.0.1:18082/realms/nico/.well-known/openid-configuration >/dev/null 2>&1 &&
     curl -fsS http://127.0.0.1:18388/healthz >/dev/null 2>&1; then
    break
  fi
  if [ "$attempt" -eq 60 ]; then
    cat "$forward_log" >&2
    echo "timed out waiting for tower-local NICo REST forwards" >&2
    exit 1
  fi
  sleep 2
done

token=$(curl -fsS -X POST \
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
    status=$(curl -sS -o "$response" -w '%{http_code}' -X "$method" \
      -H "Authorization: Bearer $token" -H 'Content-Type: application/json' \
      --data "$body" "$api_root$path")
  else
    status=$(curl -sS -o "$response" -w '%{http_code}' -X "$method" \
      -H "Authorization: Bearer $token" "$api_root$path")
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

delete_and_wait() {
  path=$1
  label=$2
  response=$(mktemp)
  status=$(curl -sS -o "$response" -w '%{http_code}' -X DELETE \
    -H "Authorization: Bearer $token" "$api_root$path")
  case "$status" in
    2??|404) ;;
    *)
      printf 'NICo REST DELETE %s returned HTTP %s\n' "$path" "$status" >&2
      cat "$response" >&2
      rm -f "$response"
      return 1
      ;;
  esac
  rm -f "$response"
  [ "$status" = 404 ] && return 0
  # REST reconciles deleted Core objects on a three-minute inventory schedule.
  # Permit two complete inventory intervals before declaring the delete stuck.
  for attempt in $(seq 1 180); do
    status=$(curl -sS -o /dev/null -w '%{http_code}' \
      -H "Authorization: Bearer $token" "$api_root$path")
    [ "$status" = 404 ] && return 0
    [ "$attempt" -ne 180 ] || {
      echo "$label deletion timed out" >&2
      return 1
    }
    sleep 2
  done
}

wait_status() {
  path=$1
  wanted=$2
  for attempt in $(seq 1 180); do
    object=$(api GET "$path")
    current=$(jq -r '.status // empty' <<<"$object")
    [ "$current" = "$wanted" ] && { printf '%s\n' "$object"; return 0; }
    [ "$current" != Error ] || { printf '%s\n' "$object" >&2; return 1; }
    sleep 2
  done
  echo "timed out waiting for $path to reach $wanted" >&2
  return 1
}

hbn_status() {
  curl -kfsS -H "Authorization: Bearer $NICO_DPU_BOOTSTRAP_TOKEN" \
    "https://$1:8765/v1/status"
}

if [ "$action" = status ]; then
  test -f "$state_file"
  jq . "$state_file"
  hbn_status 10.120.0.21 | jq .
  hbn_status 10.120.0.22 | jq .
  exit
fi

if [ "$action" = delete ]; then
  test -f "$state_file"
  for instance_id in $(jq -r '.instance_ids[]?' "$state_file"); do
    delete_and_wait "/instance/$instance_id" "instance"
  done
  prefix_id=$(jq -er .prefix_id "$state_file")
  vpc_id=$(jq -er .vpc_id "$state_file")
  delete_and_wait "/vpc-prefix/$prefix_id" "VPC prefix"
  delete_and_wait "/vpc/$vpc_id" "VPC"
  for ip in 10.120.0.21 10.120.0.22; do
    for attempt in $(seq 1 120); do
      current=$(hbn_status "$ip")
      applied=$(jq -r '.applied_revision // empty' <<<"$current")
      if [ -n "$applied" ] &&
         [ "$(jq -r --arg revision "$applied" '.revisions[$revision].dataplane == null' <<<"$current")" = true ]; then
        break
      fi
      [ "$attempt" -ne 120 ] || { jq . <<<"$current" >&2; exit 1; }
      sleep 2
    done
  done
  for pair in '10.120.0.31 10.123.0.3' '10.120.0.32 10.123.0.2'; do
    set -- $pair
    probe_status=$(curl -sS -o /dev/null -w '%{http_code}' -X POST \
      -H "Authorization: Bearer $NICO_DPU_BOOTSTRAP_TOKEN" \
      -H 'Content-Type: application/json' --data "{\"target\":\"$2\"}" \
      "http://$1:9080/v1/ping")
    if [ "$probe_status" != 422 ]; then
      echo "workload traffic remained reachable after NICo instance deletion" >&2
      exit 1
    fi
  done
  rm -f "$state_file"
  echo "NICo instances, VPC, and prefix deleted; real agents reconciled their HBN targets"
  exit
fi

service_account=$(api GET /service-account/current)
tenant_id=$(jq -er '.tenantId' <<<"$service_account")
site=$(api GET '/site?pageSize=100' | jq -ec '.[] | select(.name == "nico-e2e")' | head -n1)
site_id=$(jq -er .id <<<"$site")

root_block=$(api GET "/ipblock?siteId=$site_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-agent-root")' | head -n1 || true)
if [ -z "$root_block" ]; then
  root_block=$(jq -nc --arg site "$site_id" '{name:"vm-agent-root",description:"Real-agent FNN lab pool",siteId:$site,routingType:"DatacenterOnly",prefix:"10.123.0.0",prefixLength:16,protocolVersion:"IPv4"}' |
    { read -r body; api POST /ipblock "$body"; })
fi
root_block_id=$(jq -er .id <<<"$root_block")
wait_status "/ipblock/$root_block_id" Ready >/dev/null

allocation=$(api GET "/allocation?siteId=$site_id&resourceTypeId=$root_block_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-agent-allocation")' | head -n1 || true)
if [ -z "$allocation" ]; then
  allocation_body=$(jq -nc --arg tenant "$tenant_id" --arg site "$site_id" --arg block "$root_block_id" \
    '{name:"vm-agent-allocation",description:"Real-agent FNN tenant allocation",tenantId:$tenant,siteId:$site,allocationConstraints:[{resourceType:"IPBlock",resourceTypeId:$block,constraintType:"Reserved",constraintValue:24}]}')
  allocation=$(api POST /allocation "$allocation_body")
fi
allocation_id=$(jq -er .id <<<"$allocation")
allocation=$(wait_status "/allocation/$allocation_id" Registered)
tenant_block_id=$(jq -er '.allocationConstraints[] | select(.resourceType == "IPBlock") | .derivedResourceId' <<<"$allocation")

vpc=$(api GET "/vpc?siteId=$site_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-agent-vpc")' | head -n1 || true)
if [ -z "$vpc" ]; then
  vpc_body=$(jq -nc --arg site "$site_id" '{name:"vm-agent-vpc",description:"Real forge-dpu-agent acceptance",siteId:$site,networkVirtualizationType:"FNN",routingProfile:"external"}')
  vpc=$(api POST /vpc "$vpc_body")
fi
vpc_id=$(jq -er .id <<<"$vpc")
vpc=$(wait_status "/vpc/$vpc_id" Ready)
vni=$(jq -er .vni <<<"$vpc")

prefix=$(api GET "/vpc-prefix?vpcId=$vpc_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-agent-prefix")' | head -n1 || true)
if [ -z "$prefix" ]; then
  prefix_body=$(jq -nc --arg vpc "$vpc_id" --arg block "$tenant_block_id" '{name:"vm-agent-prefix",vpcId:$vpc,ipBlockId:$block,prefixLength:24}')
  prefix=$(api POST /vpc-prefix "$prefix_body")
fi
prefix_id=$(jq -er .id <<<"$prefix")
prefix=$(wait_status "/vpc-prefix/$prefix_id" Ready)

agent_state=/var/lib/nico-tower/dpu-agents.json
test -f "$agent_state"
instance_ids=()
for number in 1 2; do
  host_id=$(jq -er ".host_$number" "$agent_state")
  instance=$(api GET "/instance?machineId=$host_id&pageSize=100" |
    jq -ec ".[] | select(.name == \"vm-agent-workload-$number\")" | head -n1 || true)
  if [ -z "$instance" ]; then
    instance_body=$(jq -nc --arg name "vm-agent-workload-$number" \
      --arg tenant "$tenant_id" --arg vpc "$vpc_id" --arg machine "$host_id" \
      --arg prefix "$prefix_id" \
      '{name:$name,description:"Real forge-dpu-agent managed-host acceptance",tenantId:$tenant,vpcId:$vpc,machineId:$machine,ipxeScript:"#!ipxe\nexit\n",phoneHomeEnabled:false,interfaces:[{vpcPrefixId:$prefix}]}')
    instance=$(api POST /instance "$instance_body")
  fi
  instance_id=$(jq -er .id <<<"$instance")
  instance_ids+=("$instance_id")
  wait_status "/instance/$instance_id" Ready >/dev/null
done

# Read-only inspection proves the real agents submitted the Core-owned VNI to
# their NVUE targets. Tower never supplies intent to the dataplane boundary.
for ip in 10.120.0.21 10.120.0.22; do
  for attempt in $(seq 1 120); do
    current=$(hbn_status "$ip")
    applied=$(jq -r '.applied_revision // empty' <<<"$current")
    current_vni=$(jq -r --arg revision "$applied" '.revisions[$revision].dataplane.vni // empty' <<<"$current")
    if [ -n "$applied" ] && [ "$current_vni" = "$vni" ] &&
       [ "$(jq -r '.agent.active' <<<"$current")" = true ]; then
      break
    fi
    [ "$attempt" -ne 120 ] || { jq . <<<"$current" >&2; exit 1; }
    sleep 2
  done
done

probe() {
  source_ip=$1
  target_ip=$2
  curl -fsS -X POST -H "Authorization: Bearer $NICO_DPU_BOOTSTRAP_TOKEN" \
    -H 'Content-Type: application/json' --data "{\"target\":\"$target_ip\"}" \
    "http://$source_ip:9080/v1/ping" | jq -e '.success == true' >/dev/null
}
probe 10.120.0.31 10.123.0.3
probe 10.120.0.32 10.123.0.2

jq -n --arg site_id "$site_id" --arg root_block_id "$root_block_id" \
  --arg allocation_id "$allocation_id" --arg tenant_block_id "$tenant_block_id" \
  --arg vpc_id "$vpc_id" --arg prefix_id "$prefix_id" --argjson vni "$vni" \
  --arg instance_1 "${instance_ids[0]}" --arg instance_2 "${instance_ids[1]}" \
  '{site_id:$site_id,root_block_id:$root_block_id,allocation_id:$allocation_id,tenant_block_id:$tenant_block_id,vpc_id:$vpc_id,prefix_id:$prefix_id,vni:$vni,instance_ids:[$instance_1,$instance_2]}' \
  >"$state_file"
chmod 0600 "$state_file"
echo "NICo real-agent VPC ready: vpc=$vpc_id prefix=$prefix_id vni=$vni"
