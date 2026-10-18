#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
image_dir=$(cd -- "$test_dir/../../../../library/nico/lab/build/cni-image" && pwd)
work=$(mktemp -d /tmp/nico-cni-image-tests.XXXXXXXX)
trap 'rm -r -- "$work"' EXIT
for script in "$image_dir"/*.sh; do bash -n "$script"; done
# The publisher runs inside the image builder, so the E2E verifier must read
# the resulting reference from the deployed control plane, not host artifacts.
reference_command=$(sed -n '/^NICO_LOCAL_OVS_CNI_IMAGE=/,/^export NICO_LOCAL_OVS_CNI_IMAGE/p' \
  "$test_dir/../../test.sh")
test -n "$reference_command"
cat > "$work/read-reference" <<'READER'
#!/bin/sh
set -eu
test "$*" = 'shell nico-local-dpf-nico -- cat /usr/share/nico-local/ovs-cni/cni-cluster.ref'
if [ "${CNI_TEST_REFERENCE_FAIL:-false}" = true ]; then exit 42; fi
printf '%s\n' "$CNI_TEST_REFERENCE"
READER
chmod +x "$work/read-reference"
export CNI_TEST_REFERENCE=192.168.50.250:32000/nico/ovs-cni@sha256:$(printf '%064d' 1)
VM_BIN="$work/read-reference" NICO_LOCAL_OVS_CNI_ARTIFACTS="$work/no-host-artifacts" \
  sh -ec "$reference_command"'; test "$NICO_LOCAL_OVS_CNI_IMAGE" = "$CNI_TEST_REFERENCE"'
if VM_BIN="$work/read-reference" CNI_TEST_REFERENCE_FAIL=true \
  NICO_LOCAL_OVS_CNI_ARTIFACTS="$work/no-host-artifacts" sh -ec "$reference_command"; then
  echo 'E2E continued without the guest CNI image reference' >&2; exit 1
fi
echo 'E2E reads the image-owned CNI reference and propagates guest read failures.'
# The shared lab image owns the Docker/mkosi build invocations. Disabling
# metadata only in the outer shell does not cross its sudo guest boundary.
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
[[ $(rg -c 'execute_command = .*sudo env BUILDX_GIT_INFO=false BUILDX_GIT_LABELS=false BUILDX_GIT_CHECK_DIRTY=false GOFLAGS=-buildvcs=false' "$repo_root/library/nico/lab/build/Image.pkr.hcl") == 2 ]]
printf '%s\n' '{"architecture":"arm64","os":"linux"}' > "$work/config"
digest=$(sha256sum "$work/config")
digest=${digest%% *}
for format in oci classic; do
  fixture=$work/$format
  mkdir -p "$fixture/blobs/sha256"
  config=$digest.json
  if [[ $format == oci ]]; then config=blobs/sha256/$digest; fi
  cp "$work/config" "$fixture/$config"
  jq -n --arg config "$config" '[{Config:$config}]' > "$fixture/manifest.json"
  tar -czf "$work/$format.tar.gz" -C "$fixture" manifest.json "$config"
  [[ $(bash "$image_dir/archive-config-id.sh" "$work/$format.tar.gz") == sha256:$digest ]]
done
# Same filename but modified bytes must not pass as a verified identity.
printf '%s\n' 'tampered' > "$work/oci/blobs/sha256/$digest"
tar -czf "$work/tampered.tar.gz" -C "$work/oci" manifest.json "blobs/sha256/$digest"
if bash "$image_dir/archive-config-id.sh" "$work/tampered.tar.gz" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -qx 'image config digest mismatch' "$work/error"
echo 'CNI image config-identity regressions passed.'

export KUBECTL_BIN=$test_dir/kubectl-fixture.sh
export CNI_TEST_STATE=$work/operator.json CNI_TEST_CALLS=$work/calls
printf '%s\n' '{"spec":{"ovsCNI":{"image":"old:tag","cni":{"resources":{"requests":{"cpu":"20m"}}}},"other":{"preserved":true}}}' > "$CNI_TEST_STATE"
image=192.168.50.250:32000/nico/ovs-cni@sha256:$(printf '%064d' 1)
# Exercise the provisioning caller without an inherited kubectl override: the
# shared library helper cannot discover the example's guest wrapper itself.
mkdir "$work/example"
ln -s "$KUBECTL_BIN" "$work/example/guest-kubectl.sh"
provision_command=$(rg '^VM_BIN=.*bash .*configure-ovs-cni.sh' "$test_dir/../../provision-dpf.sh")
test -n "$provision_command"
env -u KUBECTL_BIN VM_BIN=unused example_dir="$work/example" repo_root="$repo_root" \
  NICO_LOCAL_OVS_CNI_IMAGE="$image" bash -ec "$provision_command" > "$work/result"
bash "$image_dir/../configure-ovs-cni.sh" "$image" > "$work/result"
jq -e --arg image "$image" '.spec.ovsCNI.cni.image == $image and
  .spec.ovsCNI.cni.resources.requests.cpu == "20m" and
  .spec.other.preserved and (.spec.ovsCNI | has("image") | not)' "$CNI_TEST_STATE" >/dev/null
# Reruns converge through the owner without changing a DaemonSet/Application.
bash "$image_dir/../configure-ovs-cni.sh" "$image" > "$work/result"
if rg -i 'daemonset|application|rollout' "$CNI_TEST_CALLS"; then exit 1; fi
before=$(wc -l < "$CNI_TEST_CALLS")
for invalid in ovs-cni:latest registry/ovs-cni:tag registry/ovs-cni@sha256:123; do
  if bash "$image_dir/../configure-ovs-cni.sh" "$invalid" > "$work/result" 2> "$work/error"; then exit 1; fi
  grep -qx 'OVS CNI image must be a registry-qualified immutable SHA256 reference' "$work/error"
done
[[ $(wc -l < "$CNI_TEST_CALLS") == "$before" ]]
for count in 0 2; do
  if CNI_TEST_OWNERS=$count bash "$image_dir/../configure-ovs-cni.sh" "$image" > "$work/result" 2> "$work/error"; then exit 1; fi
  grep -q 'expected exactly one DPFOperatorConfig' "$work/error"
done
if CNI_TEST_REJECT=true bash "$image_dir/../configure-ovs-cni.sh" "$image" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -qx 'fixture: patch rejected' "$work/error"
if CNI_TEST_STALE=true bash "$image_dir/../configure-ovs-cni.sh" "$image" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -qx 'DPFOperatorConfig did not retain the requested OVS CNI image' "$work/error"
echo 'CNI owner-selection regressions passed.'

# Image-owned first boot reads the published immutable reference without an
# outer installer, and rejects a missing reference before touching Kubernetes.
export NICO_LOCAL_OVS_CNI_IMAGE_FILE=$work/image-built-cni.ref
printf '%s\n' "$image" > "$NICO_LOCAL_OVS_CNI_IMAGE_FILE"
bash "$image_dir/../configure-ovs-cni.sh" > "$work/result"
jq -e --arg image "$image" '.spec.ovsCNI.cni.image == $image' "$CNI_TEST_STATE" >/dev/null
before=$(wc -l < "$CNI_TEST_CALLS")
if NICO_LOCAL_OVS_CNI_IMAGE_FILE="$work/missing.ref" \
  bash "$image_dir/../configure-ovs-cni.sh" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -Fxq "image-built OVS CNI reference is missing: $work/missing.ref" "$work/error"
[[ $(wc -l < "$CNI_TEST_CALLS") == "$before" ]]
echo 'Image-owned CNI selection regressions passed.'

mkdir "$work/bin" "$work/publish"
ln -s "$test_dir/registry-fixture.sh" "$work/bin/docker"
ln -s "$test_dir/registry-fixture.sh" "$work/bin/curl"
export PATH=$work/bin:$PATH
export CNI_TEST_PUBLISH_CALLS=$work/publish-calls
export CNI_TEST_REGISTRY_MANIFEST=$work/registry.json
cp "$work/classic.tar.gz" "$work/publish/cni-image.tar.gz"
printf 'localhost/nico-local-ovs-cni:0123456789abcdef\n' > "$work/publish/cni-image.ref"
printf 'sha256:%s\n' "$digest" > "$work/publish/cni-image.id"
jq -n --arg id "sha256:$digest" '{schemaVersion:2,config:{digest:$id},layers:[{digest:$id}]}' > "$CNI_TEST_REGISTRY_MANIFEST"
manifest_digest=$(sha256sum "$CNI_TEST_REGISTRY_MANIFEST")
manifest_digest=sha256:${manifest_digest%% *}
bash "$image_dir/publish.sh" "$work/publish" > "$work/result"
[[ $(<"$work/publish/cni-cluster.ref") == "192.168.50.250:32000/nico/nico-local-ovs-cni@$manifest_digest" ]]
export CNI_TEST_REGISTRY_INDEX=$work/index.json
jq -n --arg digest "$manifest_digest" '{schemaVersion:2,manifests:[{
  platform:{os:"linux",architecture:"arm64"},digest:$digest}]}' > "$CNI_TEST_REGISTRY_INDEX"
bash "$image_dir/publish.sh" "$work/publish" > "$work/result"
[[ $(<"$work/publish/cni-cluster.ref") == "192.168.50.250:32000/nico/nico-local-ovs-cni@$manifest_digest" ]]
unset CNI_TEST_REGISTRY_INDEX
if CNI_TEST_REGISTRY_FAIL=true bash "$image_dir/publish.sh" "$work/publish" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -qx 'fixture: registry unavailable' "$work/error"
jq '.config.digest="sha256:wrong"' "$CNI_TEST_REGISTRY_MANIFEST" > "$work/wrong.json"
if CNI_TEST_REGISTRY_MANIFEST=$work/wrong.json bash "$image_dir/publish.sh" "$work/publish" > "$work/result" 2> "$work/error"; then exit 1; fi
grep -qx 'registry CNI manifest does not reference the validated image config' "$work/error"
echo 'CNI local-registry publication identity regressions passed.'

# Exercise the complete public installer with the real guest-kubectl wrapper.
# Only the vm boundary is replaced; no commands are extracted from source.
export CNI_TEST_INSTALL_IMAGE=$image
export CNI_TEST_INSTALL_ARCHIVE=$work/install-archive
export CNI_TEST_INSTALL_CLEANUP=$work/install-cleanup
env -u KUBECTL_BIN VM_BIN="$test_dir/install-vm-fixture.sh" \
  bash "$test_dir/../../install-ovs-cni.sh" "$work/publish" > "$work/result"
[[ $(<"$work/publish/cni-cluster.ref") == "$image" ]]
test -f "$CNI_TEST_INSTALL_CLEANUP"
for member in publish.sh archive-config-id.sh cni-image.tar.gz cni-image.id cni-image.ref; do
  grep -Fxq "$member" "$CNI_TEST_INSTALL_ARCHIVE"
done
rm "$CNI_TEST_INSTALL_CLEANUP"
status=0
env -u KUBECTL_BIN VM_BIN="$test_dir/install-vm-fixture.sh" \
  CNI_TEST_INSTALL_PUBLISH_STATUS=42 \
  bash "$test_dir/../../install-ovs-cni.sh" "$work/publish" > "$work/result" || status=$?
[[ $status == 42 ]]
test -f "$CNI_TEST_INSTALL_CLEANUP"
echo 'Standalone CNI installation and failure cleanup passed.'
