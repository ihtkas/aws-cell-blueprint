#!/usr/bin/env bash
# Pushes an OCI image layout through ECR's layer-upload API: the emulator's /v2/
# registry can't take a chunked blob upload yet. Runs inside the aws-cli container.
# Usage: push-via-ecr-api.sh <repo> <tag> <oci-layout-dir> <manifest-digest>
set -euo pipefail
repo="$1" tag="$2" blobs="$3/blobs/sha256" manifest="${4#sha256:}"

for blob in "$blobs"/*; do
  hex="${blob##*/}"
  [[ "$hex" == "$manifest" ]] && continue
  upload_id=$(aws ecr initiate-layer-upload --repository-name "$repo" --query uploadId --output text)
  aws ecr upload-layer-part --repository-name "$repo" --upload-id "$upload_id" \
    --part-first-byte 0 --part-last-byte $(($(wc -c <"$blob") - 1)) \
    --layer-part-blob "fileb://$blob" >/dev/null
  aws ecr complete-layer-upload --repository-name "$repo" --upload-id "$upload_id" \
    --layer-digests "sha256:$hex" >/dev/null
done

aws ecr put-image --repository-name "$repo" --image-tag "$tag" \
  --image-manifest "file://$blobs/$manifest" --query 'image.imageId.imageDigest' --output text
