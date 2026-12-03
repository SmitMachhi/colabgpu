#!/usr/bin/env sh
set -eu

OS=$(uname -s | tr '[:upper:]' '[:lower:]')
ARCH=$(uname -m)

case "$OS" in
  darwin|linux) ;;
  *) echo "Unsupported OS: $OS" >&2; exit 1 ;;
esac

case "$ARCH" in
  x86_64|amd64) ARCH="amd64" ;;
  arm64|aarch64) ARCH="arm64" ;;
  *) echo "Unsupported architecture: $ARCH" >&2; exit 1 ;;
esac

ASSET="colabllm_${OS}_${ARCH}"
BASE="https://github.com/SmitMachhi/colabllm/releases/latest/download"
TMP=$(mktemp -d)
trap 'rm -rf "$TMP"' EXIT

echo "Downloading ${ASSET}..."
curl -fsSL "${BASE}/${ASSET}" -o "${TMP}/${ASSET}"
curl -fsSL "${BASE}/checksums.txt" -o "${TMP}/checksums.txt"

if command -v sha256sum >/dev/null 2>&1; then
  (cd "$TMP" && grep " ${ASSET}\$" checksums.txt | sha256sum -c -)
elif command -v shasum >/dev/null 2>&1; then
  (cd "$TMP" && grep " ${ASSET}\$" checksums.txt | shasum -a 256 -c -)
fi

DEST_DIR="${HOME}/.local/bin"
mkdir -p "$DEST_DIR"
install -m 0755 "${TMP}/${ASSET}" "${DEST_DIR}/colabllm"

"${DEST_DIR}/colabllm" version
case ":${PATH}:" in
  *":${DEST_DIR}:"*) ;;
  *) echo "Add ${DEST_DIR} to your PATH, then run: colabllm status --gpu T4,L4,A100,G4 --cu 200" ;;
esac
