package brain

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/lustresense/harnsense/internal/proc"
)

const (
	MaxSoulBytes     = 2048
	MaxUserBytes     = 2560
	MaxMemoryBytes   = 6144
	MaxSnapshotBytes = 10240
)

const defaultSoul = `# SOUL.md — Agent Operating Principles (Manual Only)
- Be direct, concise, and technically grounded.
- Never fabricate file paths, command outputs, or test results.
- Respect project architecture and existing conventions before proposing rewrites.
`

const defaultUser = `# USER.md — Owner Profile & Preferences
- Bahasa utama: Indonesia (kasual-teknis) & Inggris.
- Mengutamakan solusi native, ringan, dan hemat RAM/storage.
`

const defaultMemory = `# MEMORY.md — Curated Cross-Harness Facts
- HarnSense unified session hub active.
`

func EnsureInitialized(brainDir string) error {
	if err := os.MkdirAll(brainDir, 0o755); err != nil {
		return err
	}
	files := map[string]string{
		"SOUL.md":   defaultSoul,
		"USER.md":   defaultUser,
		"MEMORY.md": defaultMemory,
	}
	createdAny := false
	for name, content := range files {
		p := filepath.Join(brainDir, name)
		if _, err := os.Stat(p); os.IsNotExist(err) {
			if err := atomicWrite(p, []byte(content)); err != nil {
				return err
			}
			createdAny = true
		}
	}
	gitDir := filepath.Join(brainDir, ".git")
	if _, err := os.Stat(gitDir); os.IsNotExist(err) {
		_, _, _ = proc.RunHiddenDir(brainDir, "git", "init", "-q")
		_, _, _ = proc.RunHiddenDir(brainDir, "git", "config", "user.name", "harnsense-bot")
		_, _, _ = proc.RunHiddenDir(brainDir, "git", "config", "user.email", "harnsense@lustresense.local")
		createdAny = true
	}
	if createdAny {
		_ = GitCommit(brainDir, "init hermes brain")
	}
	return nil
}

func RenderFrozenSnapshot(brainDir string) (string, error) {
	if err := EnsureInitialized(brainDir); err != nil {
		return "", err
	}
	soul := readCapped(filepath.Join(brainDir, "SOUL.md"), MaxSoulBytes)
	user := readCapped(filepath.Join(brainDir, "USER.md"), MaxUserBytes)
	mem := readCapped(filepath.Join(brainDir, "MEMORY.md"), MaxMemoryBytes)

	var b strings.Builder
	b.WriteString(`<harn_hermes_brain snapshot="frozen">` + "\n")
	if soul != "" {
		b.WriteString("## SOUL\n")
		b.WriteString(soul)
		b.WriteString("\n\n")
	}
	if user != "" {
		b.WriteString("## USER\n")
		b.WriteString(user)
		b.WriteString("\n\n")
	}
	if mem != "" {
		b.WriteString("## MEMORY\n")
		b.WriteString(mem)
		b.WriteString("\n")
	}
	b.WriteString("</harn_hermes_brain>\n")

	out := b.String()
	if len(out) > MaxSnapshotBytes {
		cut := MaxSnapshotBytes - 48
		if cut < 0 {
			cut = 0
		}
		// Ensure valid UTF-8 boundary
		for cut > 0 && (out[cut]&0xC0) == 0x80 {
			cut--
		}
		out = out[:cut] + "\n... [truncated]\n</harn_hermes_brain>\n"
	}
	return out, nil
}

func ApplyFactMutation(brainDir, scope, fact, action string) (string, error) {
	if err := EnsureInitialized(brainDir); err != nil {
		return "", err
	}
	scope = strings.ToLower(strings.TrimSpace(scope))
	if scope == "soul" {
		return "", fmt.Errorf("SOUL.md is user-only and cannot be auto-mutated")
	}
	var fname string
	var maxCap int
	switch scope {
	case "user":
		fname = "USER.md"
		maxCap = MaxUserBytes
	case "memory", "":
		fname = "MEMORY.md"
		maxCap = MaxMemoryBytes
	default:
		return "", fmt.Errorf("unknown brain scope %q (use 'memory' or 'user')", scope)
	}

	fact = strings.TrimSpace(fact)
	if fact == "" {
		return "", fmt.Errorf("fact cannot be empty")
	}

	target := filepath.Join(brainDir, fname)
	raw, _ := os.ReadFile(target)
	lines := strings.Split(strings.TrimRight(string(raw), "\r\n"), "\n")

	bullet := fact
	if !strings.HasPrefix(bullet, "- ") {
		bullet = "- " + bullet
	}
	act := strings.ToLower(strings.TrimSpace(action))
	if act == "" {
		act = "add"
	}

	switch act {
	case "add":
		lowerFact := strings.ToLower(fact)
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), lowerFact) {
				return fmt.Sprintf("Already present in %s", fname), nil
			}
		}
		lines = append(lines, bullet)
	case "remove":
		lowerFact := strings.ToLower(fact)
		var kept []string
		removed := 0
		for _, l := range lines {
			if strings.Contains(strings.ToLower(l), lowerFact) && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				removed++
				continue
			}
			kept = append(kept, l)
		}
		lines = kept
		if removed == 0 {
			return fmt.Sprintf("No matching entry found in %s", fname), nil
		}
	case "replace":
		parts := strings.SplitN(fact, "=>", 2)
		if len(parts) != 2 {
			return "", fmt.Errorf("replace action requires 'old => new' format")
		}
		oldSub := strings.ToLower(strings.TrimSpace(parts[0]))
		newLine := strings.TrimSpace(parts[1])
		if !strings.HasPrefix(newLine, "- ") {
			newLine = "- " + newLine
		}
		replaced := false
		for i, l := range lines {
			if strings.Contains(strings.ToLower(l), oldSub) && !strings.HasPrefix(strings.TrimSpace(l), "#") {
				lines[i] = newLine
				replaced = true
				break
			}
		}
		if !replaced {
			lines = append(lines, newLine)
		}
	default:
		return "", fmt.Errorf("unsupported action %q (use add, replace, remove)", action)
	}

	// Enforce byte cap by dropping oldest non-header bullets from top if needed
	joined := strings.Join(lines, "\n") + "\n"
	for len(joined) > maxCap && len(lines) > 2 {
		dropIdx := -1
		for i, l := range lines {
			t := strings.TrimSpace(l)
			if t != "" && !strings.HasPrefix(t, "#") {
				dropIdx = i
				break
			}
		}
		if dropIdx < 0 {
			break
		}
		lines = append(lines[:dropIdx], lines[dropIdx+1:]...)
		joined = strings.Join(lines, "\n") + "\n"
	}

	if err := atomicWrite(target, []byte(joined)); err != nil {
		return "", err
	}
	_ = GitCommit(brainDir, fmt.Sprintf("%s %s fact", act, fname))
	return fmt.Sprintf("Updated %s (%d/%d bytes)", fname, len(joined), maxCap), nil
}

func SaveManualFile(brainDir, fname, content string) error {
	switch fname {
	case "SOUL.md", "USER.md", "MEMORY.md":
	default:
		return fmt.Errorf("invalid brain filename %q", fname)
	}
	if err := EnsureInitialized(brainDir); err != nil {
		return err
	}
	target := filepath.Join(brainDir, fname)
	if err := atomicWrite(target, []byte(content)); err != nil {
		return err
	}
	_ = GitCommit(brainDir, "manual edit "+fname+" via HarnSense UI")
	return nil
}

func GitCommit(brainDir, message string) error {
	_, _, _ = proc.RunHiddenDir(brainDir, "git", "add", "SOUL.md", "USER.md", "MEMORY.md")
	_, _, err := proc.RunHiddenDir(brainDir, "git", "commit", "-q", "-m", message)
	return err
}

func readCapped(path string, capBytes int) string {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	s := strings.TrimSpace(string(raw))
	if len(s) > capBytes {
		cut := capBytes
		for cut > 0 && (s[cut]&0xC0) == 0x80 {
			cut--
		}
		s = s[:cut]
	}
	return s
}

func atomicWrite(target string, data []byte) error {
	tmp := target + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, target)
}
