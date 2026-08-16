#!/bin/bash
set -euo pipefail

. /etc/vm/environment
: "${NICO_DPU_ADAPTER_TOKEN:?NICO_DPU_ADAPTER_TOKEN is required}"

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

adapter() {
  ip=$1
  method=$2
  body=${3:-}
  if [ -n "$body" ]; then
    curl -fsS -X "$method" -H "Authorization: Bearer $NICO_DPU_ADAPTER_TOKEN" \
      -H 'Content-Type: application/json' --data "$body" "http://$ip:9480/v1/config"
  else
    curl -fsS -X "$method" -H "Authorization: Bearer $NICO_DPU_ADAPTER_TOKEN" \
      "http://$ip:9480/v1/config"
  fi
}

adapter_status() {
  curl -fsS -H "Authorization: Bearer $NICO_DPU_ADAPTER_TOKEN" \
    "http://$1:9480/v1/status"
}

if [ "$action" = status ]; then
  test -f "$state_file"
  jq . "$state_file"
  adapter_status 10.120.0.21 | jq .
  adapter_status 10.120.0.22 | jq .
  exit
fi

if [ "$action" = delete ]; then
  test -f "$state_file"
  prefix_id=$(jq -er .prefix_id "$state_file")
  vpc_id=$(jq -er .vpc_id "$state_file")
  delete_and_wait "/vpc-prefix/$prefix_id" "VPC prefix"
  delete_and_wait "/vpc/$vpc_id" "VPC"
  adapter 10.120.0.21 DELETE >/dev/null
  adapter 10.120.0.22 DELETE >/dev/null
  rm -f "$state_file"
  echo "NICo VPC, prefix, and behavioral dataplane deleted"
  exit
fi

service_account=$(api GET /service-account/current)
tenant_id=$(jq -er '.tenantId' <<<"$service_account")
site=$(api GET '/site?pageSize=100' | jq -ec '.[] | select(.name == "nico-e2e")' | head -n1)
site_id=$(jq -er .id <<<"$site")

root_block=$(api GET "/ipblock?siteId=$site_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-behavioral-root")' | head -n1 || true)
if [ -z "$root_block" ]; then
  root_block=$(jq -nc --arg site "$site_id" '{name:"vm-behavioral-root",description:"Behavioral FNN lab pool",siteId:$site,routingType:"DatacenterOnly",prefix:"10.123.0.0",prefixLength:16,protocolVersion:"IPv4"}' |
    { read -r body; api POST /ipblock "$body"; })
fi
root_block_id=$(jq -er .id <<<"$root_block")
wait_status "/ipblock/$root_block_id" Ready >/dev/null

allocation=$(api GET "/allocation?siteId=$site_id&resourceTypeId=$root_block_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-behavioral-allocation")' | head -n1 || true)
if [ -z "$allocation" ]; then
  allocation_body=$(jq -nc --arg tenant "$tenant_id" --arg site "$site_id" --arg block "$root_block_id" \
    '{name:"vm-behavioral-allocation",description:"Behavioral FNN tenant allocation",tenantId:$tenant,siteId:$site,allocationConstraints:[{resourceType:"IPBlock",resourceTypeId:$block,constraintType:"Reserved",constraintValue:24}]}')
  allocation=$(api POST /allocation "$allocation_body")
fi
allocation_id=$(jq -er .id <<<"$allocation")
allocation=$(wait_status "/allocation/$allocation_id" Registered)
tenant_block_id=$(jq -er '.allocationConstraints[] | select(.resourceType == "IPBlock") | .derivedResourceId' <<<"$allocation")

vpc=$(api GET "/vpc?siteId=$site_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-behavioral-vpc")' | head -n1 || true)
if [ -z "$vpc" ]; then
  vpc_body=$(jq -nc --arg site "$site_id" '{name:"vm-behavioral-vpc",description:"Behavioral FNN adapter acceptance",siteId:$site,networkVirtualizationType:"FNN",routingProfile:"external"}')
  vpc=$(api POST /vpc "$vpc_body")
fi
vpc_id=$(jq -er .id <<<"$vpc")
vpc=$(wait_status "/vpc/$vpc_id" Ready)
vni=$(jq -er .vni <<<"$vpc")

prefix=$(api GET "/vpc-prefix?vpcId=$vpc_id&pageSize=100" |
  jq -ec '.[] | select(.name == "vm-behavioral-prefix")' | head -n1 || true)
if [ -z "$prefix" ]; then
  prefix_body=$(jq -nc --arg vpc "$vpc_id" --arg block "$tenant_block_id" '{name:"vm-behavioral-prefix",vpcId:$vpc,ipBlockId:$block,prefixLength:24}')
  prefix=$(api POST /vpc-prefix "$prefix_body")
fi
prefix_id=$(jq -er .id <<<"$prefix")
prefix=$(wait_status "/vpc-prefix/$prefix_id" Ready)

for ip in 10.120.0.21 10.120.0.22; do
  current=$(adapter_status "$ip")
  if [ "$(jq -r .enabled <<<"$current")" = true ]; then
    current_vpc=$(jq -r .vpc_id <<<"$current")
    current_prefix=$(jq -r .prefix_id <<<"$current")
    current_vni=$(jq -r .vni <<<"$current")
    [ "$current_vpc" = "$vpc_id" ] && [ "$current_prefix" = "$prefix_id" ] && [ "$current_vni" = "$vni" ] || {
      echo "adapter $ip has unexpected active NICo identity" >&2
      exit 1
    }
  fi
done
version_1=$(($(adapter_status 10.120.0.21 | jq -r .version) + 1))
version_2=$(($(adapter_status 10.120.0.22 | jq -r .version) + 1))
config_1=$(jq -nc --arg vpc "$vpc_id" --arg prefix "$prefix_id" --argjson vni "$vni" --argjson version "$version_1" \
  '{version:$version,vpc_id:$vpc,prefix_id:$prefix,vni:$vni,local_ip:"10.120.0.21",remote_ip:"10.120.0.22"}')
config_2=$(jq -nc --arg vpc "$vpc_id" --arg prefix "$prefix_id" --argjson vni "$vni" --argjson version "$version_2" \
  '{version:$version,vpc_id:$vpc,prefix_id:$prefix,vni:$vni,local_ip:"10.120.0.22",remote_ip:"10.120.0.21"}')
adapter 10.120.0.21 PUT "$config_1" >/dev/null
adapter 10.120.0.22 PUT "$config_2" >/dev/null

jq -n --arg site_id "$site_id" --arg root_block_id "$root_block_id" \
  --arg allocation_id "$allocation_id" --arg tenant_block_id "$tenant_block_id" \
  --arg vpc_id "$vpc_id" --arg prefix_id "$prefix_id" --argjson vni "$vni" \
  '{site_id:$site_id,root_block_id:$root_block_id,allocation_id:$allocation_id,tenant_block_id:$tenant_block_id,vpc_id:$vpc_id,prefix_id:$prefix_id,vni:$vni}' \
  >"$state_file"
chmod 0600 "$state_file"
echo "NICo behavioral VPC ready: vpc=$vpc_id prefix=$prefix_id vni=$vni"
