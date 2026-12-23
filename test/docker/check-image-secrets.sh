#!/usr/bin/env bash
#
# Fails if any layer of a container image contains the NGINX Plus repository
# certificate, key or bundle. Files deleted in a later layer still exist in the
# layer that created them, so every layer is checked, not just the final filesystem.
#
# Usage: check-image-secrets.sh <image> [container-cli]
#
set -euo pipefail

IMAGE="${1:?usage: $0 <image> [container-cli]}"
CLI="${2:-${CONTAINER_CLITOOL:-docker}}"
PATTERN='(^|/)(nginx-repo\.crt|nginx-repo\.key|nginx-repo-bundle\.crt)$'

workdir="$(mktemp -d)"
trap 'rm -rf "${workdir}"' EXIT

"${CLI}" save -o "${workdir}/image.tar" "${IMAGE}"
mkdir -p "${workdir}/image"
tar -xf "${workdir}/image.tar" -C "${workdir}/image"

found=0
while IFS= read -r -d '' blob; do
    # Image config and manifest blobs are JSON, not tar archives, so skip them.
    entries="$(tar -tf "${blob}" 2>/dev/null)" || continue
    matches="$(printf '%s\n' "${entries}" | grep -E "${PATTERN}" || true)"
    if [ -n "${matches}" ]; then
        found=1
        echo "ERROR: layer ${blob#"${workdir}/image/"} contains NGINX Plus repo credentials:"
        printf '%s\n' "${matches}" | sed 's/^/    /'
    fi
done < <(find "${workdir}/image" -type f ! -name image.tar -print0)

if [ "${found}" -ne 0 ]; then
    echo "FAIL: image ${IMAGE} leaks NGINX Plus repo credentials in its layers"
    exit 1
fi

echo "OK: no NGINX Plus repo credentials found in any layer of ${IMAGE}"
