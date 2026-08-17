#!/bin/sh
set -eu

if [ "$#" -ne 1 ]; then
  echo "usage: $0 /path/to/infra-controller" >&2
  exit 2
fi

example_dir=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)

# shellcheck disable=SC1091
. "$example_dir/versions.env"

source_dir=$(CDPATH= cd -- "$1" && pwd)
actual_revision=$(git -C "$source_dir" rev-parse HEAD)
if [ "$actual_revision" != "$NICO_GIT_REVISION" ]; then
  echo "infra-controller is at $actual_revision, expected $NICO_GIT_REVISION" >&2
  exit 1
fi
for required_path in \
  helm-prereqs/setup.sh \
  helm/Chart.yaml \
  pxe/scout-firmware-scripts \
  crates/api/Cargo.toml \
  crates/bmc-mock/Dockerfile; do
  if [ ! -e "$source_dir/$required_path" ]; then
    echo "infra-controller checkout is incomplete: missing $required_path" >&2
    echo "disable sparse checkout or use a complete clone" >&2
    exit 1
  fi
done

registry=localhost:5000/nico
tag=${NICO_CORE_IMAGE_TAG:-nico-e2e}
short_revision=$(printf '%.12s' "$actual_revision")
build_image="$registry/build-container:$tag-amd64"
runtime_image="$registry/runtime-container:$tag-amd64"
core_image="$registry/nvmetal-carbide:$tag"
agent_image="$registry/forge-dpu-agent:$tag"
bmc_image="$registry/bmc-mock:$tag"
rest_images="nico-rest-api nico-rest-workflow nico-rest-site-manager nico-rest-site-agent nico-rest-db nico-rest-cert-manager"

if ! curl -fsS http://localhost:5000/v2/ >/dev/null 2>&1; then
  if docker container inspect nico-e2e-registry >/dev/null 2>&1; then
    docker start nico-e2e-registry >/dev/null
  else
    docker run -d --name nico-e2e-registry --restart unless-stopped \
      -p 127.0.0.1:5000:5000 "$REGISTRY_IMAGE" >/dev/null
  fi
fi

attempt=0
until curl -fsS http://localhost:5000/v2/ >/dev/null 2>&1; do
  attempt=$((attempt + 1))
  if [ "$attempt" -ge 30 ]; then
    echo "local registry did not become ready on 127.0.0.1:5000" >&2
    exit 1
  fi
  sleep 1
done

docker buildx build --platform linux/amd64 --push \
  --file "$source_dir/dev/docker/Dockerfile.build-container-x86_64" \
  --tag "$build_image" "$source_dir"
docker buildx build --platform linux/amd64 --push \
  --file "$source_dir/dev/docker/Dockerfile.runtime-container-x86_64" \
  --tag "$runtime_image" "$source_dir"
docker buildx build --platform linux/amd64 --push \
  --build-arg "CONTAINER_BUILD_X86_64=$build_image" \
  --build-arg "CONTAINER_RUNTIME_X86_64=$runtime_image" \
  --build-arg "VERSION=$actual_revision" \
  --build-arg "CI_COMMIT_SHORT_SHA=$short_revision" \
  --file "$source_dir/dev/docker/Dockerfile.release-container-sa-x86_64" \
  --tag "$core_image" "$source_dir"

# Package the exact agent binary from the pinned Core build. The DPU VM runs
# this image unchanged; only its NVUE/HBN target is behavioral in QEMU.
docker buildx build --platform linux/amd64 --push \
  --build-arg "NICO_RUNTIME_IMAGE=$runtime_image" \
  --build-arg "NICO_CORE_IMAGE=$core_image" \
  --build-arg "NICO_GIT_REVISION=$actual_revision" \
  --file "$example_dir/images/dpu-agent/Dockerfile" \
  --tag "$agent_image" "$example_dir"

# Package NICo's own standalone Redfish simulator. One instance runs in each
# BMC VM, behind the same HTTPS contract used by production Site Explorer.
docker buildx build --platform linux/amd64 --push \
  --build-arg "VERSION=$actual_revision" \
  --build-arg "CI_COMMIT_SHORT_SHA=$short_revision" \
  --file "$source_dir/crates/bmc-mock/Dockerfile" \
  --tag "$bmc_image" "$source_dir"

for image in $rest_images; do
  docker buildx build --platform linux/amd64 --push \
    --build-arg TARGETOS=linux \
    --build-arg TARGETARCH=amd64 \
    --build-arg "VERSION=$actual_revision" \
    --file "$source_dir/rest-api/docker/production/Dockerfile.$image" \
    --tag "$registry/$image:$tag" \
    "$source_dir/rest-api"
done

echo "$core_image"
echo "$agent_image"
echo "$bmc_image"
