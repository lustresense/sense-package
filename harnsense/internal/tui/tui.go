package tui

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/calibrate"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/embed"
	"github.com/lustresense/harnsense/internal/lifecycle"
)

const (
	cReset  = "\033[0m"
	cBold   = "\033[1m"
	cDim    = "\033[2m"
	cCyan   = "\033[36m"
	cGreen  = "\033[32m"
	cAmber  = "\033[33m"
	cRed    = "\033[31m"
)

func Run(cfg *config.Config) error {
	reader := bufio.NewReader(os.Stdin)
	for {
		clearScreen()
		printHeader(cfg)

		fmt.Printf("  %s[1]%s Sessions & Hybrid Search\n", cCyan, cReset)
		fmt.Printf("  %s[2]%s Hermes Brain (SOUL / USER / MEMORY)\n", cCyan, cReset)
		fmt.Printf("  %s[3]%s Calibrate Harnesses (Scan & Apply)\n", cCyan, cReset)
		fmt.Printf("  %s[4]%s Run Sweep Now (Ingest + Distill + Safe Drain)\n", cCyan, cReset)
		fmt.Printf("  %s[5]%s Doctor / Health Check\n", cCyan, cReset)
		fmt.Printf("  %s[q]%s Quit\n\n", cDim, cReset)
		fmt.Printf("Pilih menu > ")

		choice, _ := reader.ReadString('\n')
		choice = strings.TrimSpace(strings.ToLower(choice))
		switch choice {
		case "1":
			menuSessions(cfg, reader)
		case "2":
			menuBrain(cfg, reader)
		case "3":
			menuCalibrate(cfg, reader)
		case "4":
			fmt.Println("\nMenjalankan sweep...")
			rep, err := lifecycle.RunSweep(cfg, false)
			if err != nil {
				fmt.Printf("%sError: %v%s\n", cRed, err, cReset)
			} else {
				fmt.Printf("%sSelesai:%s %d sesi, %d events baru, %d fakta distilled, %d quarantine, %d purge.\n",
					cGreen, cReset, rep.IngestedSessions, rep.NewEvents, rep.DistilledFacts, rep.Quarantined, rep.Purged)
			}
			pause(reader)
		case "5":
			menuDoctor(cfg, reader)
		case "q", "quit", "exit":
			return nil
		}
	}
}

func printHeader(cfg *config.Config) {
	var sCnt, eCnt int64
	if hub, err := db.Open(cfg.DBPath()); err == nil {
		if st, err := hub.Stats(); err == nil {
			sCnt, eCnt = st.Sessions, st.Events
		}
		hub.Close()
	}
	fmt.Printf("%s%sHarnSense v%s%s %sby Lustresense — Unified AI Session Hub%s\n", cBold, cCyan, config.Version, cReset, cDim, cReset)
	fmt.Printf("%sDataDir:%s %s  |  %sSessions:%s %d  |  %sEvents:%s %d\n", cDim, cReset, cfg.DataDir, cDim, cReset, sCnt, cDim, cReset, eCnt)
	fmt.Println(strings.Repeat("─", 72))
}

func menuSessions(cfg *config.Config, r *bufio.Reader) {
	hub, err := db.Open(cfg.DBPath())
	if err != nil {
		fmt.Printf("%sDB error: %v%s\n", cRed, err, cReset)
		pause(r)
		return
	}
	defer hub.Close()

	fmt.Printf("\nKetik kata kunci pencarian (kosong = tampilkan 15 sesi terbaru): ")
	q, _ := r.ReadString('\n')
	q = strings.TrimSpace(q)

	if q == "" {
		list, _ := hub.ListSessions("", "", "", 15)
		if len(list) == 0 {
			fmt.Println("Belum ada sesi di hub.db. Jalankan Sweep [4] terlebih dahulu.")
			pause(r)
			return
		}
		for i, s := range list {
			title := s.Title
			if title == "" {
				title = "(untitled)"
			}
			fmt.Printf(" %2d. [%s] %s (%d ev | #%s | %s)\n", i+1, s.Harness, title, s.EventCount, strings.Join(s.Topics, ","), s.State)
		}
		fmt.Printf("\nNomor sesi untuk baca transkrip (Enter untuk kembali): ")
		pick, _ := r.ReadString('\n')
		if idx, err := strconv.Atoi(strings.TrimSpace(pick)); err == nil && idx >= 1 && idx <= len(list) {
			txt, _ := hub.ReadSessionTranscript(list[idx-1].ID, 0, 0, 8000)
			fmt.Println("\n" + txt)
			pause(r)
		}
		return
	}

	emb := embed.New(cfg.Embeddings)
	hits, err := hub.SearchHybrid(q, "", "", "hybrid", 10, emb)
	if err != nil || len(hits) == 0 {
		fmt.Println("Tidak ada hasil cocok.")
		pause(r)
		return
	}
	for i, h := range hits {
		fmt.Printf(" %2d. [%.4f] [%s] %s\n     %s\n", i+1, h.Score, h.Harness, h.Title, strings.ReplaceAll(h.Snippet, "\n", " "))
	}
	pause(r)
}

func menuBrain(cfg *config.Config, r *bufio.Reader) {
	_ = brain.EnsureInitialized(cfg.BrainDir())
	fmt.Printf("\n[1] Lihat Frozen Snapshot  [2] Tambah Fakta ke MEMORY.md  [3] Tambah Fakta ke USER.md\nPilih > ")
	ch, _ := r.ReadString('\n')
	switch strings.TrimSpace(ch) {
	case "1":
		snap, _ := brain.RenderFrozenSnapshot(cfg.BrainDir())
		fmt.Println("\n" + snap)
	case "2", "3":
		scope := "memory"
		if strings.TrimSpace(ch) == "3" {
			scope = "user"
		}
		fmt.Printf("Masukkan fakta untuk %s.md: ", strings.ToUpper(scope))
		fact, _ := r.ReadString('\n')
		msg, err := brain.ApplyFactMutation(cfg.BrainDir(), scope, fact, "add")
		if err != nil {
			fmt.Printf("%sError: %v%s\n", cRed, err, cReset)
		} else {
			fmt.Printf("%s%s%s\n", cGreen, msg, cReset)
		}
	}
	pause(r)
}

func menuCalibrate(cfg *config.Config, r *bufio.Reader) {
	plan := calibrate.ScanDevice(cfg)
	fmt.Println("\nHasil Deteksi Harness:")
	for _, h := range plan.Harnesses {
		st := "Tidak terdeteksi"
		if h.Installed {
			if h.IsJunctionOrLink {
				st = "Symlink/Junction OK"
			} else if h.ProcessRunning {
				st = "Running (tutup dulu)"
			} else {
				st = "Terdeteksi"
			}
		}
		fmt.Printf(" - %-18s | %-20s | Aksi: %s\n", h.DisplayName, st, h.Action.Label())
	}
	fmt.Printf("\nTerapkan kalibrasi (hooks + MCP)? [y/N]: ")
	ans, _ := r.ReadString('\n')
	if strings.EqualFold(strings.TrimSpace(ans), "y") {
		logs, _ := calibrate.ApplyCalibration(plan, false)
		for _, l := range logs {
			fmt.Printf("  [%s] %s: %s\n", l.Status, l.Target, l.Detail)
		}
	}
	pause(r)
}

func menuDoctor(cfg *config.Config, r *bufio.Reader) {
	fmt.Printf("\nDataDir: %s\n", cfg.DataDir)
	if info, err := os.Stat(cfg.DBPath()); err == nil {
		fmt.Printf("hub.db:  %.2f MB\n", float64(info.Size())/(1024*1024))
	} else {
		fmt.Println("hub.db:  belum dibuat")
	}
	for _, f := range []string{"SOUL.md", "USER.md", "MEMORY.md"} {
		p := filepath.Join(cfg.BrainDir(), f)
		if info, err := os.Stat(p); err == nil {
			fmt.Printf("%-10s %d bytes\n", f, info.Size())
		}
	}
	pause(r)
}

func clearScreen() {
	fmt.Print("\033[H\033[2J")
}

func pause(r *bufio.Reader) {
	fmt.Printf("\nTekan Enter untuk lanjut...")
	_, _ = r.ReadString('\n')
}
