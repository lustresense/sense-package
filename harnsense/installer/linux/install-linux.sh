#!/usr/bin/env bash
set -euo pipefail

BIN_DIR="${HOME}/.local/bin"
SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"

echo "Installing HarnSense v1.2.2 (by Lustresense) to ${BIN_DIR}..."
mkdir -p "${BIN_DIR}"
install -m 755 "${SCRIPT_DIR}/harnsense" "${BIN_DIR}/harnsense"

if [[ ":${PATH}:" != *":${BIN_DIR}:"* ]]; then
  echo "Note: add ${BIN_DIR} to your PATH (e.g. export PATH=\"\$HOME/.local/bin:\$PATH\")"
fi

echo "Done! Run 'harnsense' for interactive TUI or 'harnsense setup' to patch harnesses."
