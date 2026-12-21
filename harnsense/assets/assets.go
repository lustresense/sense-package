package assets

import _ "embed"

//go:embed logos/harnsense-color-full.png
var LogoColorPNG []byte

//go:embed tray-ok.rgba
var TrayOkRGBA []byte

//go:embed tray-white.rgba
var TrayWhiteRGBA []byte

//go:embed tray-black.rgba
var TrayBlackRGBA []byte

// OmpExtensionTemplate is installed into ~/.omp/agent/extensions/harn-memory.ts
const OmpExtensionTemplate = `// Installed to ~/.omp/agent/extensions/harn-memory.ts by HarnSense (Lustresense)
// Injects Frozen Hermes Brain once at session_start and fires <50ms enqueue on turn_end/shutdown.
import { spawnSync } from "node:child_process";

const HARNSENSE_EXE = "__HARN_EXE__";

export default function harnMemoryExtension(pi: any) {
  let cachedBrain: string | null = null;

  pi.on("session_start", async (_event: any, ctx: any) => {
    try {
      const res = spawnSync(HARNSENSE_EXE, ["brain", "--stdout"], {
        encoding: "utf8",
        timeout: 1500,
        windowsHide: true,
      });
      if (res.status === 0 && res.stdout) {
        cachedBrain = res.stdout;
        if (typeof ctx?.injectSystemContext === "function") {
          ctx.injectSystemContext(cachedBrain);
        }
      }
    } catch {
      // Never block session startup
    }
  });

  const triggerEnqueue = (eventName: string, ctx: any) => {
    try {
      const sessionFile =
        ctx?.sessionManager?.getSessionFile?.() ?? ctx?.sessionFile ?? null;
      const payload = JSON.stringify({
        event: eventName,
        session_file: sessionFile,
        session_id: ctx?.sessionManager?.getSessionId?.() ?? null,
      });
      spawnSync(HARNSENSE_EXE, ["enqueue", "--harness", "omp"], {
        input: payload,
        encoding: "utf8",
        timeout: 500,
        windowsHide: true,
      });
    } catch {
      // Fire-and-forget
    }
  };

  pi.on("turn_end", async (_ev: any, ctx: any) => triggerEnqueue("turn_end", ctx));
  pi.on("session_shutdown", async (_ev: any, ctx: any) =>
    triggerEnqueue("session_shutdown", ctx)
  );
}
`
