package discovery

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/lustresense/mcpsense/internal/config"
)

type HarnessDef struct {
	ID              string
	Short           string
	RelPath         string
	UsesEnabledFlag bool
}

var HarnessDefs = []HarnessDef{
	{ID: "agy-cli", Short: "agy", RelPath: filepath.Join(".gemini", "config", "mcp_config.json")},
	{ID: "antigravity-ide", Short: "ide", RelPath: filepath.Join(".gemini", "antigravity", "mcp_config.json")},
	{ID: "claude-code", Short: "cld", RelPath: ".claude.json"},
	{ID: "cursor", Short: "cur", RelPath: filepath.Join(".cursor", "mcp.json")},
	{ID: "omp", Short: "omp", RelPath: filepath.Join(".omp", "agent", "mcp.json"), UsesEnabledFlag: true},
}

func HarnessPath(def HarnessDef) string {
	return filepath.Join(config.UserHome(), def.RelPath)
}

type ExternalMcp struct {
	ID           string
	Name         string
	Transport    string
	Target       string
	Health       string
	RiskTags     []string
	Drift        bool
	HasSecretEnv bool
	RemovableDir string
	Harnesses    map[string]*bool
}

type WatchCandidate struct {
	Name string
	Path string
	Kind string
}

type HarnessChange struct {
	McpID   string
	Harness string
	Enabled *bool
}

type BackupFile struct {
	Path string
	Raw  []byte
}

type BackupEntry struct {
	ID    string
	Label string
	Files []BackupFile
}

type ScanResult struct {
	External       []ExternalMcp
	OwnedHarnesses map[string]map[string]*bool
	HarnEager      bool
	Candidates     []WatchCandidate
}

func IsOwned(id string) bool {
	return id == "harn" || id == "figcraft-gatekeeper" || id == "figcraft"
}

func displayName(id string) string {
	switch id {
	case "framer":
		return "Framer"
	case "github":
		return "GitHub"
	case "9remote":
		return "9Remote"
	case "realhands":
		return "RealHands"
	case "harn":
		return "HARN Memory MCP"
	case "figcraft-gatekeeper":
		return "FigCraft Gatekeeper"
	default:
		return id
	}
}

func emptyHarnessMap() map[string]*bool {
	m := make(map[string]*bool, len(HarnessDefs))
	for _, d := range HarnessDefs {
		m[d.ID] = nil
	}
	return m
}

func boolPtr(v bool) *bool { return &v }

func detectTransportAndTarget(entry map[string]any) (string, string) {
	if u, ok := entry["url"].(string); ok && u != "" {
		return "http", u
	}
	cmd, _ := entry["command"].(string)
	var args []string
	if arr, ok := entry["args"].([]any); ok {
		for _, item := range arr {
			if s, ok := item.(string); ok {
				args = append(args, s)
			}
		}
	}
	if strings.Contains(strings.Join(args, " "), "mcp-remote") {
		for _, a := range args {
			if strings.HasPrefix(a, "https://") {
				return "http-proxy", a
			}
		}
		return "http-proxy", cmd
	}
	return "stdio", cmd
}

func classifyRisk(id, transport, target string) []string {
	lid := strings.ToLower(id)
	lt := strings.ToLower(target)
	switch {
	case strings.Contains(lid, "realhands") || strings.Contains(lt, "computer-use"):
		return []string{"desktop-control", "high-risk"}
	case strings.Contains(lid, "framer") || strings.Contains(lt, "mcp-remote"):
		return []string{"remote-oauth"}
	case strings.Contains(lid, "github"):
		return []string{"repo-access"}
	case transport == "http" && (strings.Contains(lt, "127.0.0.1") || strings.Contains(lt, "localhost")):
		return []string{"local-http"}
	default:
		return nil
	}
}

func entryEnabled(def HarnessDef, entry map[string]any) bool {
	if def.UsesEnabledFlag {
		if b, ok := entry["enabled"].(bool); ok {
			return b
		}
		return true
	}
	if b, ok := entry["disabled"].(bool); ok {
		return !b
	}
	return true
}

func hasSecretFields(entry map[string]any) bool {
	check := func(m map[string]any) bool {
		for k := range m {
			l := strings.ToLower(k)
			if strings.Contains(l, "token") || strings.Contains(l, "secret") ||
				strings.Contains(l, "key") || strings.Contains(l, "auth") ||
				strings.Contains(l, "pass") {
				return true
			}
		}
		return false
	}
	if env, ok := entry["env"].(map[string]any); ok && check(env) {
		return true
	}
	if hdr, ok := entry["headers"].(map[string]any); ok && check(hdr) {
		return true
	}
	return false
}

func probeHealth(transport, target string) string {
	if target == "" {
		return "unknown"
	}
	if transport == "stdio" {
		if _, err := os.Stat(target); err == nil {
			return "ok"
		}
		return "unreachable"
	}
	if transport == "http" && strings.HasPrefix(target, "http://") {
		rest := strings.TrimPrefix(target, "http://")
		hostPort := strings.SplitN(rest, "/", 2)[0]
		host, _, err := net.SplitHostPort(hostPort)
		if err == nil && (host == "127.0.0.1" || host == "localhost") {
			conn, err := net.DialTimeout("tcp", hostPort, 180*time.Millisecond)
			if err != nil {
				return "unreachable"
			}
			_ = conn.Close()
			return "ok"
		}
	}
	return "ok"
}

func resolveSafeUninstallDir(entry map[string]any, watchFolders []string) string {
	if len(watchFolders) == 0 {
		return ""
	}
	var cands []string
	if cwd, ok := entry["cwd"].(string); ok && cwd != "" {
		cands = append(cands, cwd)
	}
	if cmd, ok := entry["command"].(string); ok && cmd != "" {
		cands = append(cands, cmd)
	}
	if arr, ok := entry["args"].([]any); ok && len(arr) > 0 {
		if first, ok := arr[0].(string); ok && first != "" {
			cands = append(cands, first)
		}
	}

	for _, wf := range watchFolders {
		wfAbs, err := filepath.Abs(wf)
		if err != nil {
			continue
		}
		wfReal, err := filepath.EvalSymlinks(wfAbs)
		if err != nil {
			wfReal = wfAbs
		}
		wfPrefix := strings.ToLower(wfReal) + string(os.PathSeparator)
		for _, raw := range cands {
			pAbs, err := filepath.Abs(raw)
			if err != nil {
				continue
			}
			pReal, err := filepath.EvalSymlinks(pAbs)
			if err != nil {
				continue
			}
			if !strings.HasPrefix(strings.ToLower(pReal), wfPrefix) {
				continue
			}
			rel, err := filepath.Rel(wfReal, pReal)
			if err != nil || rel == "." {
				continue
			}
			first := strings.SplitN(rel, string(os.PathSeparator), 2)[0]
			fl := strings.ToLower(first)
			if fl == "mcpsense" || fl == "figcraft-mcp-gatekeeper" || fl == "node_modules" {
				continue
			}
			folder := filepath.Join(wfReal, first)
			if st, err := os.Stat(folder); err == nil && st.IsDir() {
				return folder
			}
		}
	}
	return ""
}

func ScanHarnesses(watchFolders []string) ScanResult {
	extMap := map[string]*ExternalMcp{}
	ownedMap := map[string]map[string]*bool{}
	regDirs := map[string]bool{}
	harnEager := false

	for _, def := range HarnessDefs {
		raw, err := os.ReadFile(HarnessPath(def))
		if err != nil {
			continue
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			continue
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			continue
		}
		for name, rawEntry := range servers {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			enabled := entryEnabled(def, entry)
			safeDir := resolveSafeUninstallDir(entry, watchFolders)
			if safeDir != "" {
				regDirs[strings.ToLower(safeDir)] = true
			}
			if name == "harn" && def.ID == "agy-cli" {
				if e, ok := entry["eager"].(bool); ok {
					harnEager = e
				}
			}
			if IsOwned(name) {
				if _, exists := ownedMap[name]; !exists {
					ownedMap[name] = emptyHarnessMap()
				}
				ownedMap[name][def.ID] = boolPtr(enabled)
				continue
			}
			transport, target := detectTransportAndTarget(entry)
			rec, exists := extMap[name]
			if !exists {
				rec = &ExternalMcp{
					ID:           name,
					Name:         displayName(name),
					Transport:    transport,
					Target:       target,
					Health:       probeHealth(transport, target),
					RiskTags:     classifyRisk(name, transport, target),
					RemovableDir: safeDir,
					Harnesses:    emptyHarnessMap(),
				}
				extMap[name] = rec
			}
			if rec.RemovableDir == "" && safeDir != "" {
				rec.RemovableDir = safeDir
			}
			if hasSecretFields(entry) {
				rec.HasSecretEnv = true
			}
			rec.Harnesses[def.ID] = boolPtr(enabled)
		}
	}

	keys := make([]string, 0, len(extMap))
	for k := range extMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	externals := make([]ExternalMcp, 0, len(keys))
	for _, k := range keys {
		rec := extMap[k]
		var sawTrue, sawFalse bool
		for _, v := range rec.Harnesses {
			if v == nil {
				continue
			}
			if *v {
				sawTrue = true
			} else {
				sawFalse = true
			}
		}
		rec.Drift = sawTrue && sawFalse
		externals = append(externals, *rec)
	}

	return ScanResult{
		External:       externals,
		OwnedHarnesses: ownedMap,
		HarnEager:      harnEager,
		Candidates:     scanWatchCandidates(watchFolders, regDirs),
	}
}

func scanWatchCandidates(watchFolders []string, regDirs map[string]bool) []WatchCandidate {
	var out []WatchCandidate
	for _, wf := range watchFolders {
		entries, err := os.ReadDir(wf)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			name := ent.Name()
			lower := strings.ToLower(name)
			if lower == "mcpsense" || lower == "figcraft-mcp-gatekeeper" || lower == "mcp-builder" {
				continue
			}
			full := filepath.Join(wf, name)
			_, hasSkill := os.Stat(filepath.Join(full, "SKILL.md"))
			_, hasServer := os.Stat(filepath.Join(full, "server.json"))
			_, hasMCP := os.Stat(filepath.Join(full, "mcp.json"))
			if hasSkill == nil && hasServer != nil {
				continue
			}
			hasRuntime := hasFile(full, "package.json") || hasFile(full, "pyproject.toml") || hasFile(full, "Cargo.toml") || hasFile(full, "go.mod") || hasExe(full)
			if !(hasServer == nil || hasMCP == nil || (strings.Contains(lower, "mcp") && hasRuntime)) {
				continue
			}
			canon := full
			if r, err := filepath.EvalSymlinks(full); err == nil {
				canon = r
			}
			if regDirs[strings.ToLower(canon)] {
				continue
			}
			kind := "folder"
			if hasServer == nil {
				kind = "server.json"
			} else if hasMCP == nil {
				kind = "mcp.json"
			}
			out = append(out, WatchCandidate{Name: name, Path: canon, Kind: kind})
		}
	}
	return out
}

func hasFile(dir, name string) bool {
	_, err := os.Stat(filepath.Join(dir, name))
	return err == nil
}

func hasExe(dir string) bool {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return false
	}
	for _, e := range entries {
		if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".exe") {
			return true
		}
	}
	return false
}

func findDef(id string) (HarnessDef, bool) {
	for _, d := range HarnessDefs {
		if d.ID == id {
			return d, true
		}
	}
	return HarnessDef{}, false
}

func ApplyHarnessChanges(changes []HarnessChange) (int, BackupEntry, error) {
	byHarness := map[string][]HarnessChange{}
	for _, ch := range changes {
		byHarness[ch.Harness] = append(byHarness[ch.Harness], ch)
	}

	templates := map[string]map[string]any{}
	for _, def := range HarnessDefs {
		raw, err := os.ReadFile(HarnessPath(def))
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if servers, ok := doc["mcpServers"].(map[string]any); ok {
			for k, v := range servers {
				if _, exists := templates[k]; !exists {
					if m, ok := v.(map[string]any); ok {
						templates[k] = m
					}
				}
			}
		}
	}

	var files []BackupFile
	applied := 0
	for hID, hChanges := range byHarness {
		def, ok := findDef(hID)
		if !ok {
			return 0, BackupEntry{}, fmt.Errorf("unknown harness: %s", hID)
		}
		path := HarnessPath(def)
		raw, err := os.ReadFile(path)
		if err != nil {
			return 0, BackupEntry{}, err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return 0, BackupEntry{}, err
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			return 0, BackupEntry{}, fmt.Errorf("mcpServers missing in %s", path)
		}
		modified := false
		for _, ch := range hChanges {
			if ch.Enabled == nil {
				if _, exists := servers[ch.McpID]; exists {
					delete(servers, ch.McpID)
					modified = true
					applied++
				}
				continue
			}
			en := *ch.Enabled
			if existing, ok := servers[ch.McpID].(map[string]any); ok {
				setEnabledFlag(def, existing, en)
				modified = true
				applied++
			} else if tpl, ok := templates[ch.McpID]; ok {
				cp := cloneMap(tpl)
				setEnabledFlag(def, cp, en)
				servers[ch.McpID] = cp
				modified = true
				applied++
			}
		}
		if modified {
			files = append(files, BackupFile{Path: path, Raw: raw})
			formatted, err := json.MarshalIndent(doc, "", "  ")
			if err != nil {
				return 0, BackupEntry{}, err
			}
			if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
				return 0, BackupEntry{}, err
			}
		}
	}

	bak := BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: fmt.Sprintf("%d change(s)", applied),
		Files: files,
	}
	return applied, bak, nil
}

func setEnabledFlag(def HarnessDef, entry map[string]any, enabled bool) {
	if def.UsesEnabledFlag {
		entry["enabled"] = enabled
		delete(entry, "disabled")
	} else {
		entry["disabled"] = !enabled
		delete(entry, "enabled")
	}
}

func cloneMap(src map[string]any) map[string]any {
	b, _ := json.Marshal(src)
	var dst map[string]any
	_ = json.Unmarshal(b, &dst)
	return dst
}

func RestoreBackup(entry BackupEntry) (int, error) {
	restored := 0
	for _, f := range entry.Files {
		if err := config.AtomicWriteWithBackup(f.Path, f.Raw); err != nil {
			return restored, err
		}
		restored++
	}
	return restored, nil
}

func UninstallExternalMCP(mcpID string, deleteFolder bool, watchFolders []string) (int, string, BackupEntry, error) {
	if IsOwned(mcpID) {
		return 0, "", BackupEntry{}, fmt.Errorf("refusing to uninstall owned MCP %q", mcpID)
	}
	var files []BackupFile
	removed := 0
	folderToDelete := ""

	for _, def := range HarnessDefs {
		path := HarnessPath(def)
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			continue
		}
		removedRaw, exists := servers[mcpID]
		if !exists {
			continue
		}
		if folderToDelete == "" {
			if m, ok := removedRaw.(map[string]any); ok {
				folderToDelete = resolveSafeUninstallDir(m, watchFolders)
			}
		}
		files = append(files, BackupFile{Path: path, Raw: raw})
		delete(servers, mcpID)
		formatted, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return removed, "", BackupEntry{}, err
		}
		if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
			return removed, "", BackupEntry{}, err
		}
		removed++
	}
	if removed == 0 {
		return 0, "", BackupEntry{}, fmt.Errorf("MCP %q not found in any client config", mcpID)
	}
	deletedDir := ""
	if deleteFolder && folderToDelete != "" {
		if err := os.RemoveAll(folderToDelete); err != nil {
			return removed, "", BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "uninstall " + mcpID, Files: files}, err
		}
		deletedDir = folderToDelete
	}
	return removed, deletedDir, BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: "uninstall " + mcpID,
		Files: files,
	}, nil
}
