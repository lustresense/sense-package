//go:build linux

package main

import (
	"bufio"
	"context"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/daemon"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/uninstall"
	"devbridge/internal/ui/setup"
	"devbridge/internal/ui/tui"
	"devbridge/internal/version"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
)

func main() {
	if len(os.Args) < 2 {
		printUsage()
		os.Exit(1)
	}

	cfgPath := os.Getenv("DEVBRIDGE_CONFIG")
	sub := os.Args[1]
	args := os.Args[2:]
	if extracted, rest := extractFlag(args, "--config"); extracted != "" {
		cfgPath = extracted
		args = rest
	}

	switch sub {
	case "version", "-v", "--version":
		fmt.Printf("%s v%s (linux/amd64)\n", version.AppName, version.Version)

	case "calibrate":
		fs := flag.NewFlagSet("calibrate", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "output json")
		_ = fs.Parse(args)
		cfg, err := config.Load(cfgPath)
		must(err)
		rep := calibrate.Run(cfg, cfgPath)
		if *asJSON {
			printJSON(rep)
		} else {
			fmt.Printf("BridgeSense Calibrate v%s - Verdict: %s\n", version.Version, rep.Verdict)
			fmt.Printf("Cloudflare: %s (%s)\n", rep.CloudflareState, rep.TunnelManagement)
			fmt.Printf("Ringkasan : %s\n\n", rep.Summary)
			for _, c := range rep.Checks {
				fmt.Printf("[%s] %s: %s\n", c.Status, c.Title, c.Detail)
				if c.Action != "" {
					fmt.Printf("      -> %s\n", c.Action)
				}
			}
		}
		if rep.Verdict == calibrate.VerdictBlocked {
			os.Exit(1)
		}
		if rep.Verdict == calibrate.VerdictWarn {
			os.Exit(2)
		}

	case "setup":
		must(setup.Run(cfgPath))

	case "uninstall":
		fs := flag.NewFlagSet("uninstall", flag.ExitOnError)
		keepData := fs.Bool("keep-data", false, "hapus service/app saja, simpan config & data")
		purgeAll := fs.Bool("purge-all", false, "hapus total semua data BridgeSense & blok path route")
		asJSON := fs.Bool("json", false, "output json")
		_ = fs.Parse(args)

		purge := false
		if *purgeAll {
			purge = true
		} else if *keepData {
			purge = false
		} else {
			fmt.Println("\n=== Uninstall BridgeSense ===")
			fmt.Println("  1) Uninstall App Saja (Simpan Data/Config untuk reinstall)")
			fmt.Println("  2) Clean Purge Total (Hapus semua data BridgeSense & blok /bridgesense di config.yml)")
			fmt.Print("Pilih [1/2] (default 1): ")
			line, _ := bufio.NewReader(os.Stdin).ReadString('\n')
			if strings.TrimSpace(line) == "2" {
				purge = true
			}
		}
		rep := uninstall.Run(uninstall.Options{
			PurgeData:  purge,
			ConfigPath: cfgPath,
		})
		if *asJSON {
			printJSON(rep)
			return
		}
		if rep.PurgeData {
			fmt.Println("\n[Clean Purge Total Selesai]")
		} else {
			fmt.Println("\n[Uninstall App Saja Selesai]")
		}
		for _, r := range rep.Removed {
			fmt.Println("  [-] Dihapus  :", r)
		}
		for _, k := range rep.Kept {
			fmt.Println("  [+] Disimpan :", k)
		}
		for _, w := range rep.Warnings {
			fmt.Println("  [!] Catatan  :", w)
		}

	case "serve":
		d, err := daemon.New(cfgPath)
		must(err)
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		must(d.Start(ctx))
		<-ctx.Done()
		d.Stop()

	case "tui":
		cfg, err := config.Load(cfgPath)
		must(err)
		must(tui.Run(ipc.NewClient(cfg)))

	case "status":
		fs := flag.NewFlagSet("status", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "output json")
		_ = fs.Parse(args)
		cfg, err := config.Load(cfgPath)
		must(err)
		snap, err := ipc.NewClient(cfg).Status()
		must(err)
		if *asJSON {
			printJSON(snap)
			return
		}
		cal := "N/A"
		if snap.Calibrate != nil {
			cal = string(snap.Calibrate.Verdict)
		}
		fmt.Printf("BridgeSense v%s | cal=%s | mode=%s | tunnel=%s (%s) | mcp=%s | sessions=%d | ports=%d\n",
			snap.Version, cal, snap.Mode, snap.Tunnel.Mode, snap.Tunnel.State, snap.Tunnel.MCPURL, len(snap.Sessions), len(snap.DevServers))

	case "inbox":
		fs := flag.NewFlagSet("inbox", flag.ExitOnError)
		asJSON := fs.Bool("json", false, "output json")
		_ = fs.Parse(args)
		cfg, err := config.Load(cfgPath)
		must(err)
		items, err := ipc.NewClient(cfg).Inbox()
		must(err)
		if *asJSON {
			printJSON(items)
			return
		}
		if len(items) == 0 {
			fmt.Println("No pending requests.")
			return
		}
		for _, p := range items {
			fmt.Printf("%s  PIN=%s  client=%s\n", p.ReqID, p.PIN, p.ClientName)
		}

	case "watch":
		fs := flag.NewFlagSet("watch", flag.ExitOnError)
		_ = fs.Bool("jsonl", true, "stream events as jsonl")
		_ = fs.Parse(args)
		cfg, err := config.Load(cfgPath)
		must(err)
		ctx, cancel := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
		defer cancel()
		enc := json.NewEncoder(os.Stdout)
		must(ipc.NewClient(cfg).Watch(ctx, func(ev ipc.Event) {
			_ = enc.Encode(ev)
		}))

	case "approve":
		fs := flag.NewFlagSet("approve", flag.ExitOnError)
		proj := fs.String("project", "", "project directory inside allowed_roots")
		_ = fs.Parse(args)
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "usage: devbridge approve <req_id> --project <path>")
			os.Exit(1)
		}
		cfg, err := config.Load(cfgPath)
		must(err)
		sid, err := ipc.NewClient(cfg).Approve(fs.Arg(0), *proj)
		must(err)
		printJSON(map[string]string{"status": "approved", "session_id": sid})

	case "deny":
		fs := flag.NewFlagSet("deny", flag.ExitOnError)
		reason := fs.String("reason", "denied by cli", "deny reason")
		_ = fs.Parse(args)
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "usage: devbridge deny <req_id> [--reason ...]")
			os.Exit(1)
		}
		cfg, err := config.Load(cfgPath)
		must(err)
		must(ipc.NewClient(cfg).Deny(fs.Arg(0), *reason))
		printJSON(map[string]string{"status": "denied"})

	case "mode":
		if len(args) < 1 {
			fmt.Fprintln(os.Stderr, "usage: devbridge mode <safe|yolo|auto>")
			os.Exit(1)
		}
		cfg, err := config.Load(cfgPath)
		must(err)
		m := strings.ToLower(args[0])
		must(ipc.NewClient(cfg).SetMode(config.Mode(m)))
		printJSON(map[string]string{"mode": m})

	case "tunnel":
		fs := flag.NewFlagSet("tunnel", flag.ExitOnError)
		host := fs.String("host", "", "fixed hostname (e.g. server.domain.com)")
		basePath := fs.String("base-path", "", "optional shared base path (e.g. /bridgesense)")
		tokenStdin := fs.Bool("token-stdin", false, "read Cloudflare TUNNEL_TOKEN from stdin")
		_ = fs.Parse(args)
		if fs.NArg() < 1 {
			fmt.Fprintln(os.Stderr, "usage: bridgesense tunnel <off|trial|fixed|shared> [--host domain] [--base-path /bridgesense] [--token-stdin]")
			os.Exit(1)
		}
		tok := ""
		if *tokenStdin {
			b, err := io.ReadAll(io.LimitReader(os.Stdin, 8192))
			must(err)
			tok = strings.TrimSpace(string(b))
		}
		cfg, err := config.Load(cfgPath)
		must(err)
		tm := strings.ToLower(fs.Arg(0))
		if tm == "restart" {
			must(ipc.NewClient(cfg).RestartTunnel())
			printJSON(map[string]string{"status": "restarted"})
			return
		}
		must(ipc.NewClient(cfg).SetTunnel(ipc.TunnelRequest{
			Mode:          config.TunnelMode(tm),
			FixedHostname: *host,
			BasePath:      *basePath,
			Token:         tok,
		}))
		printJSON(map[string]string{"status": "updated", "mode": tm})

	case "kill":
		cfg, err := config.Load(cfgPath)
		must(err)
		must(ipc.NewClient(cfg).KillAll())
		printJSON(map[string]string{"status": "killed"})

	default:
		printUsage()
		os.Exit(1)
	}
}

func extractFlag(args []string, name string) (string, []string) {
	out := make([]string, 0, len(args))
	val := ""
	for i := 0; i < len(args); i++ {
		if args[i] == name && i+1 < len(args) {
			val = args[i+1]
			i++
			continue
		}
		if strings.HasPrefix(args[i], name+"=") {
			val = strings.TrimPrefix(args[i], name+"=")
			continue
		}
		out = append(out, args[i])
	}
	return val, out
}

func printUsage() {
	fmt.Println("BridgeSense v" + version.Version + " (Linux Service + Setup Wizard + TUI + Uninstall + Agentic CLI)")
	fmt.Println("Usage:")
	fmt.Println("  bridgesense setup                             Setup Bebas (Folder, Port, Mode, Shared /path, Subdomain, Apex, Trial)")
	fmt.Println("  bridgesense calibrate [--json]                Preflight check Cloudflare, domain & ports (non-destructive)")
	fmt.Println("  bridgesense uninstall [--keep-data|--purge-all] Uninstall interaktif (Simpan Data vs Clean Purge Total)")
	fmt.Println("  bridgesense serve [--config path]             Run background daemon")
	fmt.Println("  devbridge tui                               Attach minimalist SSH TUI (tekan U untuk Uninstall)")
	fmt.Println("  devbridge status [--json]                   Inspect daemon, calibrate, tunnel & sessions")
	fmt.Println("  devbridge inbox [--json]                    List pending approvals")
	fmt.Println("  devbridge watch [--jsonl]                   Stream real-time events (NDJSON)")
	fmt.Println("  devbridge approve <id> --project <p>        Approve & bind folder")
	fmt.Println("  devbridge deny <id> [--reason ...]          Deny request")
	fmt.Println("  devbridge mode <safe|yolo|auto>             Switch security mode")
	fmt.Println("  bridgesense tunnel <off|trial|fixed|shared> [--host h] [--base-path /bridgesense] [--token-stdin]")
	fmt.Println("  devbridge kill                              Instant Kill Switch")
}

func printJSON(v any) {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	_ = enc.Encode(v)
}

func must(err error) {
	if err != nil {
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}
