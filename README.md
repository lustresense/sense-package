# Sense Package by Lustresense

Monorepo source code resmi untuk rangkaian tools native **Pure Go (`CGO_ENABLED=0`)** dari **Lustresense** — zero WebView2, zero GPU/OpenGL DLLs, zero CMD popup.

## Paket di Repo Ini

| Folder | Aplikasi | Versi | Deskripsi |
| --- | --- | --- | --- |
| `mcpsense/` | **MCPSense** | `v0.5.4` | Native Win32 MCP Gatekeeper, Auto-Discovery & Client Availability Matrix (termasuk kalibrasi HarnSense) |
| `harnsense/` | **HarnSense** | `v1.2.2` | Unified AI Session Hub (`hub.db`), Hybrid FTS5+Vector Search, Hermes Brain, Harness Calibrator & MCP Server |
| `bridgesense/` | **BridgeSense** | `v0.0.24` | Local Dev-Server & File-System MCP Bridge dengan Multi-Door Exclusive Leases & Cloudflare Tunnel Manager |

## Cara Build Cepat

Semua proyek menggunakan Pure Go (`CGO_ENABLED=0`):

```bash
# Contoh build HarnSense (Windows GUI + CLI & Linux CLI)
cd harnsense
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/harnsense.exe ./cmd/harnsense
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w -H=windowsgui" -o dist/harnsense-app.exe ./cmd/harnsense-app
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags="-s -w" -o dist/harnsense ./cmd/harnsense
```
