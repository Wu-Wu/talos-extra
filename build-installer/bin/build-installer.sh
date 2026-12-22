#!/bin/bash
set -euo pipefail

# Build a Proxmox VE Talos installer image

TALOS_VERSION=""
ARCH="amd64"
PUSH=1
OUT_DIR="${OUT_DIR:-/tmp/out}"
# CI runners pass PVTHUB_REGISTRY (the externally reachable registry
# interface); REGISTRY stays the plain override, the internal host the default
REGISTRY="${PVTHUB_REGISTRY:-${REGISTRY:-harbor.v.zyxmasta.net}}"
REPOSITORY="${REPOSITORY:-talos/pve-iris}"

# Custom meminfo-service extension: whitespace-separated candidate registries,
# the first pullable one wins. The default is the internal registry interface
# (local builds); CI passes ghcr first and the external interface last.
# Pinned by manifest-list digest (v0.1.6; identical digest in ghcr and the
# private registry). MEMINFO_VERSION is informational, kept in sync by hand.
MEMINFO_VERSION="v0.1.6"
MEMINFO_DIGEST="sha256:b430c477165e8b6ed8f875d58080c9a70d870113aa943aeb3b15a1d70237a7de"
MEMINFO_SOURCES="${MEMINFO_SOURCES:-${REGISTRY}/talos/meminfo-service}"

# Pinned by manifest-list digest only (tags kept in comments): tags are
# mutable upstream, and a moved tag behind a stale tag@digest reference is
# rejected by docker as inconsistent. Upstream retagged iscsi-tools:v0.2.0
# with a build against a newer base (NEEDED libcrypto.so.4) and that broke
# iSCSI on Talos v1.13 nodes. The digests below are the official extension
# set for Talos v1.14.7 through v1.14.9 (verified identical across the
# patch series) - after bumping the Talos version, regenerate them
# from ghcr.io/siderolabs/extensions:v<ver> (image-digests file inside that
# image).
EXTENSIONS=(
    # util-linux-tools:2.42.2
    "ghcr.io/siderolabs/util-linux-tools@sha256:f93f23e96b28e00228cf9a006a15c1648bd5975be989adb1bee6c05c046001a1"
    # iscsi-tools:v0.2.0
    "ghcr.io/siderolabs/iscsi-tools@sha256:584e1d106e424d3e17ddd43bddf892b386748f10d11a9fd024a358f0d42c0a2e"
    # qemu-guest-agent:11.1.1
    "ghcr.io/siderolabs/qemu-guest-agent@sha256:c396304665b7aa10ee0d6cc5094c7426025846b06e06f3fa576af48fca75b3a4"
    # custom extensions
    # "${REGISTRY}/talos/core-utils:9.11.0"
)

usage() {
    cat <<EOF
Usage: $(basename "$0") [VERSION] [options]

Build a Talos installer image (nocloud platform) with the system
extensions listed in the script, then push it to the registry.

Arguments:
  VERSION            Talos version to build, optionally with an image
                     revision suffix -rN (default: v1.14.9). The -rN suffix
                     only changes the image tag; the Talos build is the base
                     vX.Y.Z (e.g. v1.13.13-r1 = revision 1 of the v1.13.13
                     installer image).

Options:
  --arch ARCH        Target architecture: amd64|arm64 (default: amd64)
  --no-push          Build only, skip the registry push
  --force            Overwrite the target tag if it already exists
  --out-dir DIR      Directory for the installer tar (default: /tmp/out)
  -h, --help         Show this help

Environment overrides: PVTHUB_REGISTRY, REGISTRY, REPOSITORY, MEMINFO_SOURCES
EOF
}

while [ $# -gt 0 ]; do
    case "$1" in
        -h|--help)
            usage
            exit 0
            ;;
        --arch)
            ARCH="${2:?--arch requires a value}"
            shift 2
            ;;
        --arch=*)
            ARCH="${1#*=}"
            shift
            ;;
        --no-push)
            PUSH=0
            shift
            ;;
        --force)
            FORCE=1
            shift
            ;;
        --out-dir)
            OUT_DIR="${2:?--out-dir requires a value}"
            shift 2
            ;;
        --out-dir=*)
            OUT_DIR="${1#*=}"
            shift
            ;;
        -*)
            echo "ERROR: unknown flag: $1" >&2
            usage >&2
            exit 2
            ;;
        *)
            TALOS_VERSION="$1"
            shift
            ;;
    esac
done

TALOS_VERSION="${TALOS_VERSION:-v1.14.9}"
# IMAGE_TAG is the tag of the built image; a trailing -rN is an image
# revision on top of the base Talos version (stripped for the imager).
IMAGE_TAG="${TALOS_VERSION}"
TALOS_VERSION="${IMAGE_TAG%%-r*}"
INSTALLER_FILE="${OUT_DIR}/installer-${ARCH}.tar"
IMAGE_NAME="${REGISTRY}/${REPOSITORY}:${IMAGE_TAG}"

echo "Building installer image ${IMAGE_NAME} (arch: ${ARCH})..."

# --- preflight: fail before the multi-gigabyte pull ---
if ! docker info >/dev/null 2>&1; then
    echo "ERROR: docker daemon is not available" >&2
    exit 1
fi

if ! [[ "$IMAGE_TAG" =~ ^v[0-9]+\.[0-9]+\.[0-9]+(-r[0-9]+)?$ ]]; then
    echo "ERROR: version '${IMAGE_TAG}' does not match vX.Y.Z[-rN]" >&2
    exit 1
fi

if ! [[ "$ARCH" =~ ^(amd64|arm64)$ ]]; then
    echo "ERROR: arch '${ARCH}' must be amd64 or arm64" >&2
    exit 1
fi

for image in "ghcr.io/siderolabs/imager:${TALOS_VERSION}" "${EXTENSIONS[@]}"; do
    if ! docker manifest inspect "$image" >/dev/null 2>&1; then
        echo "ERROR: image not found or not pullable: $image" >&2
        exit 1
    fi
done

# --- pick the meminfo-service source: the first pullable candidate wins ---
read -ra meminfo_sources <<< "$MEMINFO_SOURCES"
MEMINFO_IMAGE=""
for src in "${meminfo_sources[@]}"; do
    if docker manifest inspect "${src}@${MEMINFO_DIGEST}" >/dev/null 2>&1; then
        MEMINFO_IMAGE="${src}@${MEMINFO_DIGEST}"
        echo "meminfo-service extension source: ${MEMINFO_IMAGE}"
        break
    fi
    echo "meminfo-service not pullable from ${src}, trying the next source..." >&2
done
if [ -z "$MEMINFO_IMAGE" ]; then
    echo "ERROR: meminfo-service ${MEMINFO_VERSION} (${MEMINFO_DIGEST}) not pullable from: ${MEMINFO_SOURCES}" >&2
    exit 1
fi

if [ "$PUSH" = "1" ] && docker manifest inspect "$IMAGE_NAME" >/dev/null 2>&1 \
        && [ "${FORCE:-0}" != "1" ]; then
    echo "ERROR: ${IMAGE_NAME} already exists in ${REGISTRY}." >&2
    echo "       Bump the version or re-run with --force to overwrite." >&2
    exit 1
fi

mkdir -p "$OUT_DIR"
# Previous runs leave a root-owned tar behind; clean it from a root
# container instead of requiring sudo on the host
if [ -e "$INSTALLER_FILE" ]; then
    docker run --rm -v "${OUT_DIR}:/out" alpine:3.20 \
        rm -f "/out/installer-${ARCH}.tar"
fi

imager_args=(installer --platform nocloud --arch "$ARCH")
for ext in "${EXTENSIONS[@]}"; do
    imager_args+=(--system-extension-image "$ext")
done
imager_args+=(--system-extension-image "$MEMINFO_IMAGE")

docker run --rm -t --platform "linux/${ARCH}" -v "${OUT_DIR}:/out" \
    "ghcr.io/siderolabs/imager:${TALOS_VERSION}" \
    "${imager_args[@]}"

if [ ! -e "$INSTALLER_FILE" ]; then
    echo "ERROR: imager finished but ${INSTALLER_FILE} is missing" >&2
    exit 1
fi
echo "Installer tar ready: ${INSTALLER_FILE}"

if [ "$PUSH" != "1" ]; then
    echo "--no-push given, skipping registry push."
    exit 0
fi

echo "Pushing installer image to registry..."
loaded=$(docker load -i "$INSTALLER_FILE" | sed -n 's/^Loaded image: //p')
if [ -z "$loaded" ]; then
    echo "ERROR: could not determine the loaded image tag" >&2
    exit 1
fi
echo "Loaded image: ${loaded}"
docker tag "$loaded" "$IMAGE_NAME"

docker push "$IMAGE_NAME"
docker inspect --format='Pushed digest: {{index .RepoDigests 0}}' "$IMAGE_NAME"
echo "Image available at: ${IMAGE_NAME}"
echo "Usage:"
echo "$ talosctl -n node_name upgrade -i ${IMAGE_NAME}"
