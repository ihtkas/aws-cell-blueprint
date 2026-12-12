#!/usr/bin/env bash
# Terraform is the mise-pinned binary. The AWS CLI runs in a container that shares
# the emulator container's network.
set -euo pipefail
usage="usage: emu.sh start | stop | tf <args> | aws <args> | push-ops-image <repo> <tag>"

SPIKE_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
EMU_HOME="$SPIKE_DIR/.emu-home"
EMU_DIR="$EMU_HOME/.aws/emulator/9297"
CLI_IMAGE="amazon/aws-cli:2.43.7"
CRANE_IMAGE="gcr.io/go-containerregistry/crane:v0.22.1"
# busybox 1.37, linux/arm64. Must match ops_image_digest in emulator.tfvars.
OPS_IMAGE_DIGEST="sha256:d82c2ab94640ded77cf76514ce6a84870761105058a4a9e51b05a8a79be97a6c"

emu_vars=(
  AWS_ENDPOINT_URL=https://127.0.0.1:9297
  AWS_SHARED_CREDENTIALS_FILE="$EMU_DIR/emulator_credentials"
  AWS_CONFIG_FILE="$EMU_DIR/config"
  AWS_CA_BUNDLE="$EMU_DIR/ca.pem"
  AWS_EC2_METADATA_DISABLED=true
  AWS_DISABLE_HOST_PREFIX_INJECTION=true
  AWS_REGION=ap-southeast-1
)
emu_env=()
for v in "${emu_vars[@]}"; do emu_env+=(-e "$v"); done

start() {
  docker build -q -t aws-emulator:spike "$SPIKE_DIR"
  mkdir -p "$EMU_HOME/.aws/emulator"
  docker run -d --rm --name aws-emu --memory=2g --memory-swap=2g \
    -p 127.0.0.1:9297:9297 -e HOME="$EMU_HOME" \
    -v "$EMU_HOME/.aws/emulator:$EMU_HOME/.aws/emulator" aws-emulator:spike -p 9297
  curl -sf --retry 30 --retry-delay 1 --retry-all-errors --cacert "$EMU_DIR/ca.pem" https://127.0.0.1:9297/__admin/health
}

stop() { docker stop aws-emu; }

tf() {
  cd "$SPIKE_DIR"
  env -u AWS_ACCESS_KEY_ID -u AWS_SECRET_ACCESS_KEY -u AWS_SESSION_TOKEN -u AWS_PROFILE \
    "${emu_vars[@]}" TF_IN_AUTOMATION=1 mise exec -- terraform "$@"
}

aws() {
  docker run --rm --network container:aws-emu "${emu_env[@]}" \
    -v "$EMU_HOME:$EMU_HOME" "$CLI_IMAGE" "$@"
}

push-ops-image() {
  docker run --rm -v "$EMU_HOME:$EMU_HOME" "$CRANE_IMAGE" \
    pull --format oci "busybox@$OPS_IMAGE_DIGEST" "$EMU_HOME/ops-image"
  docker run --rm --network container:aws-emu "${emu_env[@]}" -v "$EMU_HOME:$EMU_HOME" \
    -v "$SPIKE_DIR/push-via-ecr-api.sh:/push.sh:ro" --entrypoint bash "$CLI_IMAGE" \
    /push.sh "$1" "$2" "$EMU_HOME/ops-image" "$OPS_IMAGE_DIGEST"
}

case "${1:-}" in
  start | stop | tf | aws | push-ops-image) "$@" ;;
  *) echo "$usage" >&2; exit 2 ;;
esac
