#!/bin/sh
set -eu

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
KUBECTL_BIN=${KUBECTL_BIN:-/snap/microk8s/current/kubectl}
KUBECONFIG=${KUBECONFIG:-$HOME/.kube/config}
PXE_ARTIFACT_IMAGE=${NICO_LOCAL_PXE_ARTIFACT_IMAGE:-127.0.0.1:5000/nico/nico-local-pxe-artifacts:nico-local}
X86_PXE_BOOT_URL=${NICO_LOCAL_X86_PXE_BOOT_URL:-http://192.168.49.201:8080/public/blobs/internal/x86_64/ipxe.efi}
ARM_PXE_BOOT_URL=${NICO_LOCAL_ARM_PXE_BOOT_URL:-http://192.168.49.201:8080/public/blobs/internal/aarch64/ipxe.efi}
STATIC_PXE_URL=${NICO_LOCAL_STATIC_PXE_URL:-http://192.168.49.201:8080}
LEGACY_STATIC_PXE_URL=http://192.168.49.202:8080

kube() {
  "$KUBECTL_BIN" --kubeconfig "$KUBECONFIG" "$@"
}

ready_pod() {
  deployment=$1
  kube get pods -n nico-system -l "app.kubernetes.io/name=$deployment" -o json |
    jq -er '
      [.items[] |
        select(.status.phase == "Running") |
        select(any(.status.conditions[]?; .type == "Ready" and .status == "True"))
      ] | sort_by(.metadata.creationTimestamp) | last | .metadata.name
    '
}

kube get crd network-attachment-definitions.k8s.cni.cncf.io >/dev/null 2>&1 || {
  echo "Multus is not enabled; run 'sudo microk8s enable multus' and retry" >&2
  exit 1
}
ip link show nico-vm-admin >/dev/null 2>&1 || {
  echo "host bridge nico-vm-admin is missing; run ./export-networks.sh first" >&2
  exit 1
}
ip link show nico-vm-fabric >/dev/null 2>&1 || {
  echo "host bridge nico-vm-fabric is missing; run ./export-networks.sh first" >&2
  exit 1
}
site_config=$(kube get configmap nico-api-site-config-files -n nico-system \
  -o jsonpath='{.data.nico-api-site-config\.toml}')
printf '%s\n' "$site_config" | grep -F 'prefix = "192.168.50.0/24"' >/dev/null || {
  echo "NICo site config is missing the 192.168.50.0/24 BMC underlay; see README.md" >&2
  exit 1
}
printf '%s\n' "$site_config" | grep -F 'allow_insecure_discovery = true' >/dev/null || {
  echo "NICo site config must enable insecure discovery for the local mock BMC certificates; see README.md" >&2
  exit 1
}

# These are top-level TOML keys. Insert them immediately before the first table
# in both compatibility copies rather than appending them inside a table.
kube get configmap nico-api-site-config-files -n nico-system -o json |
  jq --arg x86_pxe_boot_url "$X86_PXE_BOOT_URL" --arg arm_pxe_boot_url "$ARM_PXE_BOOT_URL" '
    def set_top_level($name; $value):
      if test("(?m)^" + $name + "[[:space:]]*=") then
        gsub("(?m)^" + $name + "[[:space:]]*=.*$"; $name + " = \"" + $value + "\"")
      else
        sub("(?m)^\\["; $name + " = \"" + $value + "\"\n\n[")
      end;
    def set_top_level_bool($name; $value):
      if test("(?m)^" + $name + "[[:space:]]*=") then
        gsub("(?m)^" + $name + "[[:space:]]*=.*$"; $name + " = " + ($value | tostring))
      else
        sub("(?m)^\\["; $name + " = " + ($value | tostring) + "\n\n[")
      end;
    .data |= with_entries(
      if (.key | endswith("site-config.toml")) then
        .value |= (
          set_top_level("x86_pxe_boot_url_override"; $x86_pxe_boot_url) |
          set_top_level("arm_pxe_boot_url_override"; $arm_pxe_boot_url) |
          set_top_level("initial_dpu_agent_upgrade_policy"; "off") |
          set_top_level_bool("tpm_required"; false)
        )
      else . end
    )
  ' | kube apply -f - >/dev/null

kube apply -f "$example_dir/k8s/networks.yaml"
kube create configmap nico-local-pxe-autoexec -n nico-system \
  --from-file="autoexec.ipxe=$example_dir/boot-artifacts/arm64.ipxe" \
  --dry-run=client -o yaml | kube apply -f - >/dev/null

for service in nico-pxe-external nico-pxe-external-80; do
  kube annotate service "$service" -n nico-system \
    metallb.universe.tf/loadBalancerIPs=192.168.49.201 --overwrite >/dev/null
done
if ! kube get service nico-pxe-external -n nico-system -o json |
  jq -e 'any(.spec.ports[]; .name == "tftp" and .port == 69 and .protocol == "UDP")' >/dev/null; then
  kube patch service nico-pxe-external -n nico-system --type json -p \
    '[{"op":"add","path":"/spec/ports/-","value":{"name":"tftp","port":69,"protocol":"UDP","targetPort":69}}]' >/dev/null
fi

pxe_patch=$(jq -c --arg image "$PXE_ARTIFACT_IMAGE" \
  '.spec.template.spec.initContainers[0].image = $image |
   (.spec.template.spec.containers[] | select(.name == "nico-local-tftp") | .image) = $image' \
  "$example_dir/k8s/pxe-patch.json")
kube patch deployment nico-pxe -n nico-system --type strategic -p "$pxe_patch" >/dev/null

existing_static_pxe_url=$(kube get configmap nico-pxe-env-config -n nico-system \
  -o jsonpath='{.data.CARBIDE_STATIC_PXE_URL}' 2>/dev/null || true)
if [ -n "$existing_static_pxe_url" ] && \
   [ "$existing_static_pxe_url" != "$STATIC_PXE_URL" ] && \
   [ "$existing_static_pxe_url" != "$LEGACY_STATIC_PXE_URL" ]; then
  echo "nico-pxe-env-config already has a different CARBIDE_STATIC_PXE_URL: $existing_static_pxe_url" >&2
  exit 1
fi
kube get configmap nico-pxe-env-config -n nico-system -o json |
  jq --arg url "$STATIC_PXE_URL" '.data.CARBIDE_STATIC_PXE_URL = $url' |
  kube apply -f - >/dev/null

dhcp_image=$(kube get deployment nico-dhcp -n nico-system -o jsonpath='{.spec.template.spec.containers[0].image}')
sed "s|NICO_DHCP_IMAGE|$dhcp_image|" "$example_dir/k8s/dhcp-relay.yaml" | kube apply -f -

update_attachment() {
  deployment=$1
  attachment=$2
  patch=$(jq -nc --arg attachment "$attachment" '{spec:{strategy:{type:"Recreate",rollingUpdate:null},template:{metadata:{annotations:{"k8s.v1.cni.cncf.io/networks":$attachment}}}}}')
  kube patch deployment "$deployment" -n nico-system --type merge -p "$patch" >/dev/null
}

admin_dhcp='[{"name":"vm-bmc-admin","interface":"bmcadmin","ips":["192.168.49.200/24","192.168.50.200/24"]}]'
admin_proxy='[{"name":"vm-bmc-admin","interface":"bmcadmin","ips":["192.168.49.210/24","192.168.50.210/24"]}]'
admin_pxe='[{"name":"vm-bmc-admin","interface":"bmcadmin","ips":["192.168.49.231/24"]}]'
api_networks='[{"name":"vm-fabric","interface":"fabric","ips":["10.120.0.176/24"]},{"name":"vm-bmc-admin","interface":"bmcadmin","ips":["192.168.49.176/24","192.168.50.176/24"]}]'

kube get configmap nico-dhcp-config -n nico-system -o json |
  jq '.data["kea_config.json"] |= (fromjson | .Dhcp4["interfaces-config"].interfaces = ["eth0", "bmcadmin"] | tojson)' |
  kube apply -f - >/dev/null
kube scale deployment/nico-bmc-proxy -n nico-system --replicas=1 >/dev/null
update_attachment nico-dhcp "$admin_dhcp"
update_attachment nico-bmc-proxy "$admin_proxy"
update_attachment nico-pxe "$admin_pxe"
update_attachment nico-api "$api_networks"
kube rollout restart deployment/nico-pxe -n nico-system >/dev/null
kube rollout restart deployment/nico-api -n nico-system >/dev/null

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api nico-local-dhcp-relay; do
  kube rollout status deployment/"$deployment" -n nico-system --timeout=8m
done

for deployment in nico-pxe nico-dhcp nico-bmc-proxy nico-api; do
  pod=$(ready_pod "$deployment")
  kube get pod "$pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' | jq -e 'length >= 2' >/dev/null
done

relay_pod=$(ready_pod nico-local-dhcp-relay)
kube get pod "$relay_pod" -n nico-system -o jsonpath='{.metadata.annotations.k8s\.v1\.cni\.cncf\.io/network-status}' |
  jq -e '
    any(.[]; .interface == "bmcadmin" and
      any(.ips[]?; . == "192.168.49.1") and
      any(.ips[]?; . == "192.168.50.1"))
  ' >/dev/null

echo "NICo is attached to bmc-admin and fabric; the fake-DPU PXE artifacts are live"
