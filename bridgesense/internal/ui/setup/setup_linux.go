//go:build linux

package setup

import (
	"bufio"
	"context"
	"devbridge/internal/core/calibrate"
	"devbridge/internal/core/config"
	"devbridge/internal/core/ipc"
	"devbridge/internal/core/tunnel"
	"devbridge/internal/version"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

func Run(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	in := bufio.NewReader(os.Stdin)
	ask := func(prompt, def string) string {
		if def != "" {
			fmt.Printf("%s [%s]: ", prompt, def)
		} else {
			fmt.Printf("%s: ", prompt)
		}
		line, _ := in.ReadString('\n')
		line = strings.TrimSpace(line)
		if line == "" {
			return def
		}
		return line
	}

	fmt.Println()
	fmt.Printf("\x1b[1;36m  ╭─┬─┬─╮  \x1b[1;37mDEVBRIDGE v%s\x1b[0m — Setup Wizard (Linux)\n", version.Version)
	fmt.Println("\x1b[1;34m  ◉━╩━╩━◉  \x1b[2mAtur folder, port, mode akses, dan tunnel sebebas kebutuhan\x1b[0m")
	fmt.Println()

	fmt.Println("[1/4] Menjalankan Preflight Calibrate (read-only)...")
	rep := calibrate.Run(cfg, cfgPath)
	fmt.Printf("      Verdict    : %s\n", rep.Verdict)
	fmt.Printf("      Cloudflare : %s (%s)\n", rep.CloudflareState, rep.TunnelManagement)
	if len(rep.ExistingDomains) > 0 {
		fmt.Printf("      Domain ada : %s\n", strings.Join(rep.ExistingDomains, ", "))
	}
	fmt.Printf("      Ringkasan  : %s\n", rep.Summary)

	if rep.CloudflareState == calibrate.CFNotInstalled {
		ans := strings.ToLower(ask("cloudflared belum terpasang. Unduh otomatis resmi (verifikasi SHA-256)? (y/N)", "y"))
		if ans == "y" || ans == "ya" {
			done := make(chan error, 1)
			prov := tunnel.NewProvisioner(func(ev string, data map[string]any) {
				if m, ok := data["message"].(string); ok && m != "" {
					fmt.Println("      ->", m)
				}
				if step, _ := data["step"].(string); step == tunnel.WizardError {
					e, _ := data["error"].(string)
					done <- fmt.Errorf("%s", e)
				} else if step == tunnel.WizardIdle {
					done <- nil
				}
			})
			_ = prov.InstallCloudflared(func(binPath string) {
				cfg.Tunnel.CloudflaredPath = binPath
				_ = config.Save(cfgPath, cfg)
			})
			if err := <-done; err != nil {
				return err
			}
			rep = calibrate.Run(cfg, cfgPath)
		} else {
			return fmt.Errorf("cloudflared diperlukan untuk menjalankan tunnel")
		}
	}

	fmt.Println("\n[2/4] Konfigurasi Dasar (Tekan Enter untuk default)")
	proj := ask("      Folder project default", cfg.DefaultProject)
	if proj != "" {
		cfg.DefaultProject = proj
		found := false
		for _, r := range cfg.AllowedRoots {
			if r == proj {
				found = true
				break
			}
		}
		if !found {
			cfg.AllowedRoots = append([]string{proj}, cfg.AllowedRoots...)
		}
	}
	listen := ask("      Port lokal MCP", rep.SuggestedMCPAddr)
	if listen != "" {
		cfg.ListenMCP = listen
	}
	modeStr := strings.ToLower(ask("      Mode akses awal (safe / yolo / auto)", string(cfg.DefaultMode)))
	switch config.Mode(modeStr) {
	case config.ModeSafe, config.ModeYolo, config.ModeAuto:
		cfg.DefaultMode = config.Mode(modeStr)
	}
	if err := config.Save(cfgPath, cfg); err != nil {
		return err
	}

	client := ipc.NewClient(cfg)
	daemonOnline := false
	if _, err := client.Status(); err == nil {
		daemonOnline = true
		_ = client.UpdateSetup(ipc.SetupConfigRequest{
			DefaultProject: cfg.DefaultProject,
			AllowedRoots:   cfg.AllowedRoots,
			DefaultMode:    cfg.DefaultMode,
			ListenMCP:      cfg.ListenMCP,
		})
	}

	fmt.Println("\n[3/4] Bebas Pilih Mode Tunnel")
	fmt.Println("  1) Numpang Domain Eksisting (/path, mis. app.domainanda.com/devbridge)")
	fmt.Println("  2) Bikin Subdomain Baru (mis. server.domainmu.com)")
	fmt.Println("  3) Domain Mentah / Apex (mis. devku.com)")
	fmt.Println("  4) Mode Trial Cepat (trycloudflare.com — tanpa akun/domain)")
	fmt.Println("  5) Token Manual (paste TUNNEL_TOKEN dari Cloudflare Zero Trust)")

	defChoice := "2"
	if len(rep.ExistingDomains) > 0 {
		defChoice = "1"
	}
	choice := ask("Pilih mode [1/2/3/4/5]", defChoice)

	suggestedExisting := ""
	suggestedParent := ""
	if len(rep.ExistingDomains) > 0 {
		suggestedExisting = rep.ExistingDomains[0]
		parts := strings.Split(strings.TrimSpace(strings.ToLower(suggestedExisting)), ".")
		if len(parts) >= 2 {
			suggestedParent = strings.Join(parts[len(parts)-2:], ".")
		}
	}

	// Option 4: Trial
	if choice == "4" {
		fmt.Println("\n[4/4] Mengaktifkan Mode Trial (trycloudflare.com)...")
		cfg.Tunnel.Mode = config.TunnelTrial
		cfg.Tunnel.BasePath = ""
		if err := config.Save(cfgPath, cfg); err != nil {
			return err
		}
		if daemonOnline {
			if err := client.WizardStartTrial(); err != nil {
				return err
			}
			fmt.Println("Mode Trial aktif! Cek URL MCP dengan: devbridge status")
		} else {
			fmt.Println("Config Trial tersimpan. Jalankan service: sudo systemctl restart devbridge")
		}
		return nil
	}

	// Option 1: Shared Domain Path Routing (/devbridge)
	if choice == "1" {
		host := ""
		chosenCfg := rep.ExistingConfigPath
		if len(rep.ExistingDomains) > 0 {
			fmt.Println("\nDomain terdeteksi di cloudflared perangkat ini:")
			for i, d := range rep.ExistingDomains {
				srcFile := rep.DomainConfigs[d]
				if srcFile != "" {
					fmt.Printf("  %d) %s  (%s)\n", i+1, d, srcFile)
				} else {
					fmt.Printf("  %d) %s\n", i+1, d)
				}
			}
			manualIdx := len(rep.ExistingDomains) + 1
			fmt.Printf("  %d) Ketik domain lain secara manual\n", manualIdx)
			domPick := ask(fmt.Sprintf("Pilih nomor domain [1-%d]", manualIdx), "1")
			if idx, convErr := strconv.Atoi(domPick); convErr == nil && idx >= 1 && idx <= len(rep.ExistingDomains) {
				host = rep.ExistingDomains[idx-1]
				if cf, ok := rep.DomainConfigs[host]; ok && cf != "" {
					chosenCfg = cf
				}
			}
		}
		if host == "" {
			host = ask("Domain eksisting (mis. app.domainanda.com)", suggestedExisting)
		}
		bp := ask("Path prefix bebas (mis. /devbridge)", "/devbridge")
		fmt.Printf("\n[4/4] Memasang Shared Path Route untuk https://%s%s/mcp ...\n", host, bp)
		var res *tunnel.PathRouteResult
		if daemonOnline {
			res, err = client.WizardProvisionPath(tunnel.PathRouteRequest{
				Hostname:   host,
				BasePath:   bp,
				ConfigPath: chosenCfg,
			})
		} else {
			res, err = tunnel.ApplyPathRoute(rep.CloudflaredBinary, chosenCfg, host, bp, cfg.ListenMCP)
			if err == nil {
				cfg.Tunnel.Mode = config.TunnelShared
				cfg.Tunnel.FixedHostname = res.Hostname
				cfg.Tunnel.BasePath = res.BasePath
				cfg.Tunnel.SharedConfigFile = res.ConfigPath
				err = config.Save(cfgPath, cfg)
			}
		}
		if err != nil {
			return err
		}
		fmt.Printf("\nBerhasil! Endpoint MCP: %s\n", res.MCPURL)
		fmt.Printf("Catatan: %s\n", res.Instructions)
		return nil
	}

	// Option 5: Manual Token
	if choice == "5" {
		host := ask("Hostname Fixed (mis. server.domainmu.com)", cfg.Tunnel.FixedHostname)
		tok := ask("Paste TUNNEL_TOKEN", "")
		if host == "" || tok == "" {
			return fmt.Errorf("hostname dan token wajib diisi")
		}
		if daemonOnline {
			return client.SetTunnel(ipc.TunnelRequest{Mode: config.TunnelFixed, FixedHostname: host, Token: tok})
		}
		if err := config.SaveTunnelToken(cfg.Tunnel.TokenFile, tok); err != nil {
			return err
		}
		cfg.Tunnel.Mode = config.TunnelFixed
		cfg.Tunnel.FixedHostname = host
		cfg.Tunnel.BasePath = ""
		cfg.Tunnel.ConfigFile = ""
		if err := config.Save(cfgPath, cfg); err != nil {
			return err
		}
		fmt.Println("Config Fixed (Token Manual) tersimpan. Jalankan: sudo systemctl restart devbridge")
		return nil
	}

	// Option 2 (Subdomain) or Option 3 (Apex)
	isApex := choice == "3"
	var hostname string
	if isApex {
		hostname = ask("Domain Mentah / Apex (mis. devku.com)", suggestedParent)
	} else {
		pref := ask("Nama Subdomain (mis. server)", "server")
		dom := ask("Domain Induk (mis. domainanda.com)", suggestedParent)
		hostname = strings.Trim(pref, ".") + "." + strings.Trim(dom, ".")
	}

	cleanHost, err := tunnel.ValidateHostname(hostname)
	if err != nil {
		return err
	}
	forceApex := false
	if isApex {
		if conflict, detail := tunnel.CheckExistingDNS(cleanHost); conflict {
			fmt.Printf("\n[PERINGATAN] Domain mentah %s sudah aktif (%s)!\n", cleanHost, detail)
			ov := strings.ToLower(ask("Tetap timpa DNS Apex? (y = Timpa / n = Batal)", "n"))
			if ov != "y" && ov != "ya" {
				return fmt.Errorf("dibatalkan demi keamanan domain utama")
			}
			forceApex = true
		}
	}

	fmt.Printf("\n[4/4] Auto-Provisioning Terisolasi untuk https://%s/mcp ...\n", cleanHost)
	fmt.Println("      (Aman: tidak menyentuh ~/.cloudflared/config.yml atau cert.pem lama)")

	if daemonOnline {
		ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
		defer cancel()
		errCh := make(chan error, 1)
		go func() {
			_ = client.Watch(ctx, func(ev ipc.Event) {
				if ev.Event == "wizard.auth_url" {
					if u, ok := ev.Data["auth_url"].(string); ok && u != "" {
						fmt.Printf("\n>>> BUKA URL INI DI BROWSER & KLIK AUTHORIZE:\n    %s\n\n", u)
					}
				} else if ev.Event == "wizard.progress" {
					step, _ := ev.Data["step"].(string)
					msg, _ := ev.Data["message"].(string)
					if msg != "" {
						fmt.Printf("  [%s] %s\n", step, msg)
					}
					if step == tunnel.WizardConnected {
						errCh <- nil
					} else if step == tunnel.WizardError || step == tunnel.WizardCanceled {
						errCh <- fmt.Errorf("%s", msg)
					}
				}
			})
		}()
		if err := client.WizardProvisionFixed(tunnel.ProvisionRequest{
			Hostname:  cleanHost,
			IsApex:    isApex,
			ForceApex: forceApex,
		}); err != nil {
			return err
		}
		return <-errCh
	}

	done := make(chan error, 1)
	prov := tunnel.NewProvisioner(func(ev string, data map[string]any) {
		if ev == "wizard.auth_url" {
			if u, ok := data["auth_url"].(string); ok && u != "" {
				fmt.Printf("\n>>> BUKA URL INI DI BROWSER & KLIK AUTHORIZE:\n    %s\n\n", u)
			}
			return
		}
		step, _ := data["step"].(string)
		msg, _ := data["message"].(string)
		if msg != "" {
			fmt.Printf("  [%s] %s\n", step, msg)
		}
		if step == tunnel.WizardConnected {
			done <- nil
		} else if step == tunnel.WizardError || step == tunnel.WizardCanceled {
			done <- fmt.Errorf("%s", msg)
		}
	})
	err = prov.ProvisionFixed(rep.CloudflaredBinary, cfg, tunnel.ProvisionRequest{
		Hostname:  cleanHost,
		IsApex:    isApex,
		ForceApex: forceApex,
	}, func(res tunnel.ProvisionResult) error {
		cfg.Tunnel.Mode = config.TunnelFixed
		cfg.Tunnel.FixedHostname = res.Hostname
		cfg.Tunnel.BasePath = ""
		cfg.Tunnel.TunnelID = res.TunnelID
		cfg.Tunnel.TunnelName = res.TunnelName
		cfg.Tunnel.ConfigFile = res.ConfigFile
		return config.Save(cfgPath, cfg)
	})
	if err != nil {
		return err
	}
	if err := <-done; err != nil {
		return err
	}
	fmt.Println("\nSelesai! Jalankan service dengan: sudo systemctl restart devbridge")
	return nil
}
