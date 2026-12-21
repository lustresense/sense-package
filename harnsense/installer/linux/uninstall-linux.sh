#!/usr/bin/env bash
set -euo pipefail

echo "Uninstalling HarnSense binary (preserving your hub.db and Hermes Brain)..."
rm -f "${HOME}/.local/bin/harnsense"
if [ -w "/usr/local/bin/harnsense" ]; then
  rm -f "/usr/local/bin/harnsense"
fi
echo "HarnSense binary removed. Data directory (~/.harnsense or ~/.harn) was preserved."
