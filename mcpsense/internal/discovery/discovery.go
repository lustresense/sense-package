package discovery

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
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
	ID            string
	Name          string
	Transport     string
	Target        string
	Health        string
	RiskTags      []string
	Drift         bool
	HasSecretEnv  bool
	RemovableDir  string
	Harnesses     map[string]*bool
	Args          []string
	NonSecretEnv  map[string]string
	SecretEnvKeys []string
	Hidden        bool
	Alias         string
	Category      string
	Note          string
}

type HarnessDiffRow struct {
	HarnessID string
	Short     string
	Present   bool
	Enabled   bool
	Transport string
	Target    string
	Args      []string
	Differs   bool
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

type HarnessAudit struct {
	HarnessID    string
	Short        string
	Path         string
	Exists       bool
	Valid        bool
	ErrMsg       string
	ServerCount  int
	EnabledCount int
	HarnPresent  bool
	HarnEnabled  bool
	HarnKey      string
}

type ScanResult struct {
	External       []ExternalMcp
	OwnedHarnesses map[string]map[string]*bool
	HarnEager      bool
	HarnMatrixKey  string
	Candidates     []WatchCandidate
	HarnessAudits  []HarnessAudit
}

func IsOwned(id string) bool {
	switch strings.ToLower(strings.TrimSpace(id)) {
	case "harn", "harnsense", "figcraft-gatekeeper", "figcraft", "bridgesense", "devbridge":
		return true
	default:
		return false
	}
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
	case "harnsense":
		return "HarnSense Memory MCP"
	case "figcraft-gatekeeper", "figcraft":
		return "FigCraft Gatekeeper"
	case "bridgesense", "devbridge":
		return "BridgeSense Remote MCP"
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

var secretKeySubstrings = []string{
	"TOKEN", "SECRET", "PASSWORD", "API_KEY", "APIKEY",
	"KEY", "AUTH", "COOKIE", "CREDENTIAL", "PRIVATE",
}

func isSecretKey(k string) bool {
	up := strings.ToUpper(k)
	for _, sub := range secretKeySubstrings {
		if strings.Contains(up, sub) {
			return true
		}
	}
	return false
}

func hasSecretFields(entry map[string]any) bool {
	check := func(m map[string]any) bool {
		for k := range m {
			if isSecretKey(k) || strings.Contains(strings.ToUpper(k), "PASS") {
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

func extractStringSlice(raw any) []string {
	arr, ok := raw.([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	out := make([]string, 0, len(arr))
	for _, item := range arr {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func mergeRiskTags(base, override []string) []string {
	if len(base) == 0 && len(override) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(base)+len(override))
	out := make([]string, 0, len(base)+len(override))
	add := func(tags []string) {
		for _, t := range tags {
			trimmed := strings.TrimSpace(t)
			if trimmed == "" {
				continue
			}
			key := strings.ToLower(trimmed)
			if seen[key] {
				continue
			}
			seen[key] = true
			out = append(out, trimmed)
		}
	}
	add(base)
	add(override)
	if len(out) == 0 {
		return nil
	}
	return out
}

func probeHealth(transport, target string) string {
	if target == "" {
		return "unknown"
	}
	if transport == "stdio" {
		if _, err := os.Stat(target); err == nil {
			return "ok"
		}
		if _, err := exec.LookPath(target); err == nil {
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
		if config.IsDriveRoot(wf) {
			continue
		}
		wfAbs, err := filepath.Abs(wf)
		if err != nil {
			continue
		}
		wfReal, err := filepath.EvalSymlinks(wfAbs)
		if err != nil {
			wfReal = wfAbs
		}
		if config.IsDriveRoot(wfReal) {
			continue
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
			if config.IsDriveRoot(folder) {
				continue
			}
			if st, err := os.Stat(folder); err == nil && st.IsDir() {
				return folder
			}
		}
	}
	return ""
}

func ScanHarnesses(watchFolders []string) ScanResult {
	return ScanHarnessesWithMeta(watchFolders, nil, nil, nil)
}

func ScanHarnessesWithMeta(watchFolders []string, extraOwned map[string]bool, hidden map[string]bool, meta map[string]config.ExternalMeta) ScanResult {
	extMap := map[string]*ExternalMcp{}
	extSecretSets := map[string]map[string]bool{}
	ownedMap := map[string]map[string]*bool{}
	regDirs := map[string]bool{}
	harnEager := false
	harnMatrixKey := "harn"
	audits := make([]HarnessAudit, 0, len(HarnessDefs))

	for _, def := range HarnessDefs {
		hPath := HarnessPath(def)
		audit := HarnessAudit{
			HarnessID: def.ID,
			Short:     def.Short,
			Path:      hPath,
		}
		raw, err := os.ReadFile(hPath)
		if err != nil {
			if !os.IsNotExist(err) {
				audit.ErrMsg = err.Error()
			}
			audits = append(audits, audit)
			continue
		}
		audit.Exists = true
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			audit.ErrMsg = "invalid JSON: " + err.Error()
			audits = append(audits, audit)
			continue
		}
		audit.Valid = true
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			audits = append(audits, audit)
			continue
		}
		for name, rawEntry := range servers {
			entry, ok := rawEntry.(map[string]any)
			if !ok {
				continue
			}
			enabled := entryEnabled(def, entry)
			audit.ServerCount++
			if enabled {
				audit.EnabledCount++
			}
			safeDir := resolveSafeUninstallDir(entry, watchFolders)
			if safeDir != "" {
				regDirs[strings.ToLower(safeDir)] = true
			}
			lowerName := strings.ToLower(name)
			if lowerName == "harn" || lowerName == "harnsense" {
				audit.HarnPresent = true
				audit.HarnEnabled = enabled
				audit.HarnKey = name
				if lowerName == "harnsense" {
					harnMatrixKey = name
				}
				if def.ID == "agy-cli" {
					if e, ok := entry["eager"].(bool); ok {
						harnEager = e
					}
				}
			}
			if IsOwned(name) || extraOwned[name] {
				if _, exists := ownedMap[name]; !exists {
					ownedMap[name] = emptyHarnessMap()
				}
				ownedMap[name][def.ID] = boolPtr(enabled)
				// Also mirror harnsense under canonical "harn" slot if not already set
				if lowerName == "harnsense" {
					if _, exists := ownedMap["harn"]; !exists {
						ownedMap["harn"] = emptyHarnessMap()
					}
					if ownedMap["harn"][def.ID] == nil {
						ownedMap["harn"][def.ID] = boolPtr(enabled)
					}
				}
				continue
			}
			transport, target := detectTransportAndTarget(entry)
			rec, exists := extMap[name]
			if !exists {
				m := meta[name]
				disp := displayName(name)
				if strings.TrimSpace(m.Alias) != "" {
					disp = m.Alias
				}
				rec = &ExternalMcp{
					ID:           name,
					Name:         disp,
					Transport:    transport,
					Target:       target,
					Health:       probeHealth(transport, target),
					RiskTags:     mergeRiskTags(classifyRisk(name, transport, target), m.RiskTags),
					RemovableDir: safeDir,
					Harnesses:    emptyHarnessMap(),
					Args:         extractStringSlice(entry["args"]),
					Hidden:       hidden[name],
					Alias:        m.Alias,
					Category:     m.Category,
					Note:         m.Note,
				}
				extMap[name] = rec
			}
			if rec.RemovableDir == "" && safeDir != "" {
				rec.RemovableDir = safeDir
			}
			if hasSecretFields(entry) {
				rec.HasSecretEnv = true
			}
			if env, ok := entry["env"].(map[string]any); ok {
				for k, v := range env {
					if isSecretKey(k) {
						rec.HasSecretEnv = true
						if extSecretSets[name] == nil {
							extSecretSets[name] = map[string]bool{}
						}
						extSecretSets[name][k] = true
						continue
					}
					if rec.NonSecretEnv == nil {
						rec.NonSecretEnv = map[string]string{}
					}
					if _, already := rec.NonSecretEnv[k]; !already {
						if s, ok := v.(string); ok {
							rec.NonSecretEnv[k] = s
						} else {
							rec.NonSecretEnv[k] = fmt.Sprint(v)
						}
					}
				}
			}
			rec.Harnesses[def.ID] = boolPtr(enabled)
		}
		audits = append(audits, audit)
	}

	keys := make([]string, 0, len(extMap))
	for k := range extMap {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	externals := make([]ExternalMcp, 0, len(keys))
	for _, k := range keys {
		rec := extMap[k]
		if ss := extSecretSets[k]; len(ss) > 0 {
			skeys := make([]string, 0, len(ss))
			for sk := range ss {
				skeys = append(skeys, sk)
			}
			sort.Strings(skeys)
			rec.SecretEnvKeys = skeys
		}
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
		HarnMatrixKey:  harnMatrixKey,
		Candidates:     scanWatchCandidates(watchFolders, regDirs),
		HarnessAudits:  audits,
	}
}

var skipWatchDirs = map[string]bool{
	"node_modules":            true,
	".git":                    true,
	".venv":                   true,
	"venv":                    true,
	"dist":                    true,
	"build":                   true,
	"target":                  true,
	"__pycache__":             true,
	"mcpsense":                true,
	"figcraft-mcp-gatekeeper": true,
	"mcp-builder":             true,
}

func scanWatchCandidates(watchFolders []string, regDirs map[string]bool) []WatchCandidate {
	var out []WatchCandidate
	seen := map[string]bool{}

	checkDir := func(full, name string) (cand *WatchCandidate, isSkillOnly bool, isRegistered bool) {
		canon := full
		if r, err := filepath.EvalSymlinks(full); err == nil {
			canon = r
		}
		key := strings.ToLower(canon)
		if regDirs[key] {
			return nil, false, true
		}
		hasSkill := hasFile(full, "SKILL.md")
		hasServer := hasFile(full, "server.json")
		hasMCP := hasFile(full, "mcp.json")
		if hasSkill && !hasServer {
			return nil, true, false
		}
		lower := strings.ToLower(name)
		hasRuntime := hasFile(full, "package.json") || hasFile(full, "pyproject.toml") || hasFile(full, "Cargo.toml") || hasFile(full, "go.mod") || hasExe(full)
		if !(hasServer || hasMCP || (strings.Contains(lower, "mcp") && hasRuntime)) {
			return nil, false, false
		}
		if seen[key] {
			return nil, false, false
		}
		seen[key] = true
		kind := "folder"
		if hasServer {
			kind = "server.json"
		} else if hasMCP {
			kind = "mcp.json"
		}
		return &WatchCandidate{Name: name, Path: canon, Kind: kind}, false, false
	}

	for _, wf := range watchFolders {
		if config.IsDriveRoot(wf) {
			continue
		}
		entries, err := os.ReadDir(wf)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if !ent.IsDir() {
				continue
			}
			name := ent.Name()
			if skipWatchDirs[strings.ToLower(name)] {
				continue
			}
			full := filepath.Join(wf, name)
			cand, skillOnly, registered := checkDir(full, name)
			if registered || skillOnly {
				continue
			}
			if cand != nil {
				out = append(out, *cand)
				continue
			}
			subEntries, err := os.ReadDir(full)
			if err != nil {
				continue
			}
			for _, sub := range subEntries {
				if !sub.IsDir() {
					continue
				}
				subName := sub.Name()
				if skipWatchDirs[strings.ToLower(subName)] {
					continue
				}
				subFull := filepath.Join(full, subName)
				subCand, _, _ := checkDir(subFull, subName)
				if subCand != nil {
					out = append(out, *subCand)
				}
			}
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
	return ApplyHarnessChangesWithFallbacks(changes, nil)
}

func ApplyHarnessChangesWithFallbacks(changes []HarnessChange, fallbacks map[string]map[string]any) (int, BackupEntry, error) {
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
	for k, v := range fallbacks {
		if _, exists := templates[k]; !exists && v != nil {
			templates[k] = v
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
			servers = map[string]any{}
			doc["mcpServers"] = servers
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
		if config.IsDriveRoot(folderToDelete) {
			return removed, "", BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "uninstall " + mcpID, Files: files}, fmt.Errorf("refusing to delete drive root %q", folderToDelete)
		}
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

func SetHarnEager(eager bool) error {
	def, ok := findDef("agy-cli")
	if !ok {
		return fmt.Errorf("agy-cli harness definition missing")
	}
	path := HarnessPath(def)
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		return err
	}
	servers, ok := doc["mcpServers"].(map[string]any)
	if !ok {
		return fmt.Errorf("mcpServers missing in %s", path)
	}
	harn, ok := servers["harnsense"].(map[string]any)
	if !ok {
		harn, ok = servers["harn"].(map[string]any)
	}
	if !ok {
		return fmt.Errorf("harn/harnsense entry missing in %s", path)
	}
	harn["eager"] = eager
	formatted, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return config.AtomicWriteWithBackup(path, append(formatted, '\n'))
}

func slugifyID(raw string) string {
	var b strings.Builder
	prevDash := false
	for _, r := range strings.ToLower(strings.TrimSpace(raw)) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			b.WriteRune(r)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return "mcp-server"
	}
	return out
}

func readSmallFile(path string, maxBytes int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxBytes+1))
	if err != nil {
		return nil, err
	}
	if int64(len(data)) > maxBytes {
		return nil, fmt.Errorf("file too large: %s", path)
	}
	return data, nil
}

func safeJoinInside(base, rel string) (string, bool) {
	if strings.TrimSpace(rel) == "" {
		return "", false
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", false
	}
	joined := rel
	if !filepath.IsAbs(joined) {
		joined = filepath.Join(baseAbs, rel)
	}
	joinedAbs, err := filepath.Abs(joined)
	if err != nil {
		return "", false
	}
	prefix := strings.ToLower(baseAbs) + string(os.PathSeparator)
	if !strings.HasPrefix(strings.ToLower(joinedAbs), prefix) {
		return "", false
	}
	return joinedAbs, true
}

func SuggestCandidateSpec(c WatchCandidate) (id, name, command string, args []string, cwd string) {
	name = strings.TrimSpace(c.Name)
	id = slugifyID(name)
	cwd = strings.TrimSpace(c.Path)
	if cwd == "" || config.IsDriveRoot(cwd) {
		return id, name, "", nil, cwd
	}
	st, err := os.Stat(cwd)
	if err != nil || !st.IsDir() {
		return id, name, "", nil, cwd
	}

	// 1. Inspect server.json / mcp.json
	for _, fname := range []string{"server.json", "mcp.json"} {
		raw, err := readSmallFile(filepath.Join(cwd, fname), 256*1024)
		if err != nil {
			continue
		}
		var doc map[string]any
		if json.Unmarshal(raw, &doc) != nil {
			continue
		}
		if s, ok := doc["id"].(string); ok && strings.TrimSpace(s) != "" {
			id = slugifyID(s)
		}
		if s, ok := doc["name"].(string); ok && strings.TrimSpace(s) != "" {
			name = strings.TrimSpace(s)
			if _, hasID := doc["id"].(string); !hasID {
				id = slugifyID(name)
			}
		}
		if cmd, ok := doc["command"].(string); ok && strings.TrimSpace(cmd) != "" {
			command = strings.TrimSpace(cmd)
			args = extractStringSlice(doc["args"])
			if dcwd, ok := doc["cwd"].(string); ok && strings.TrimSpace(dcwd) != "" {
				if safe, ok := safeJoinInside(cwd, dcwd); ok {
					cwd = safe
				}
			}
			return id, name, command, args, cwd
		}
		if servers, ok := doc["mcpServers"].(map[string]any); ok && len(servers) > 0 {
			keys := make([]string, 0, len(servers))
			for k := range servers {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			k := keys[0]
			if entry, ok := servers[k].(map[string]any); ok {
				if cmd, ok := entry["command"].(string); ok && strings.TrimSpace(cmd) != "" {
					id = slugifyID(k)
					command = strings.TrimSpace(cmd)
					args = extractStringSlice(entry["args"])
					if dcwd, ok := entry["cwd"].(string); ok && strings.TrimSpace(dcwd) != "" {
						if safe, ok := safeJoinInside(cwd, dcwd); ok {
							cwd = safe
						}
					}
					return id, name, command, args, cwd
				}
			}
		}
	}

	// 2. Inspect .exe directly inside candidate folder
	if entries, err := os.ReadDir(cwd); err == nil {
		var exes []string
		for _, e := range entries {
			if !e.IsDir() && strings.EqualFold(filepath.Ext(e.Name()), ".exe") {
				exes = append(exes, e.Name())
			}
		}
		if len(exes) > 0 {
			sort.Strings(exes)
			chosen := exes[0]
			for _, ex := range exes {
				stem := strings.TrimSuffix(ex, filepath.Ext(ex))
				if strings.EqualFold(stem, c.Name) {
					chosen = ex
					break
				}
			}
			command = filepath.Join(cwd, chosen)
			return id, name, command, nil, cwd
		}
	}

	// 3. Inspect package.json
	if raw, err := readSmallFile(filepath.Join(cwd, "package.json"), 256*1024); err == nil {
		var pkg map[string]any
		if json.Unmarshal(raw, &pkg) == nil {
			pkgName, _ := pkg["name"].(string)
			pkgName = strings.TrimSpace(pkgName)
			if pkgName != "" {
				name = pkgName
				short := pkgName
				if idx := strings.LastIndex(short, "/"); idx >= 0 {
					short = short[idx+1:]
				}
				id = slugifyID(short)
			}
			if mainPath, ok := pkg["main"].(string); ok && strings.TrimSpace(mainPath) != "" {
				if safe, ok := safeJoinInside(cwd, mainPath); ok {
					if _, err := os.Stat(safe); err == nil {
						return id, name, "node", []string{safe}, cwd
					}
				}
			}
			switch bin := pkg["bin"].(type) {
			case string:
				if safe, ok := safeJoinInside(cwd, bin); ok {
					if _, err := os.Stat(safe); err == nil {
						return id, name, "node", []string{safe}, cwd
					}
				}
			case map[string]any:
				keys := make([]string, 0, len(bin))
				for k := range bin {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					if rel, ok := bin[k].(string); ok {
						if safe, ok := safeJoinInside(cwd, rel); ok {
							if _, err := os.Stat(safe); err == nil {
								return id, name, "node", []string{safe}, cwd
							}
						}
					}
				}
			}
			if pkgName != "" {
				return id, name, "npx", []string{"-y", pkgName}, cwd
			}
		}
	}

	return id, name, "", nil, cwd
}

func validateMCPID(id string) error {
	if id == "" {
		return fmt.Errorf("MCP id is required")
	}
	if strings.ContainsAny(id, " \t\r\n\x00/\\") {
		return fmt.Errorf("invalid MCP id %q", id)
	}
	return nil
}

func RegisterMCPInHarnesses(id, command string, args []string, cwd string, harnesses []string) (int, BackupEntry, error) {
	id = strings.TrimSpace(id)
	command = strings.TrimSpace(command)
	cwd = strings.TrimSpace(cwd)
	if err := validateMCPID(id); err != nil {
		return 0, BackupEntry{}, err
	}
	if command == "" {
		return 0, BackupEntry{}, fmt.Errorf("command is required")
	}
	if strings.ContainsAny(command, "\r\n\x00") || strings.ContainsAny(cwd, "\r\n\x00") {
		return 0, BackupEntry{}, fmt.Errorf("command or cwd contains invalid characters")
	}
	if len(harnesses) == 0 {
		return 0, BackupEntry{}, fmt.Errorf("at least one harness must be selected")
	}

	seen := map[string]bool{}
	var defs []HarnessDef
	for _, hID := range harnesses {
		if seen[hID] {
			continue
		}
		seen[hID] = true
		def, ok := findDef(hID)
		if !ok {
			return 0, BackupEntry{}, fmt.Errorf("unknown harness: %s", hID)
		}
		defs = append(defs, def)
	}

	var files []BackupFile
	applied := 0
	for _, def := range defs {
		path := HarnessPath(def)
		raw, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "register " + id, Files: files}, err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "register " + id, Files: files}, err
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			servers = map[string]any{}
			doc["mcpServers"] = servers
		}
		entry, ok := servers[id].(map[string]any)
		if !ok {
			entry = map[string]any{}
		}
		entry["command"] = command
		if len(args) > 0 {
			cp := make([]string, len(args))
			copy(cp, args)
			entry["args"] = cp
		} else {
			delete(entry, "args")
		}
		if cwd != "" {
			entry["cwd"] = cwd
		} else {
			delete(entry, "cwd")
		}
		setEnabledFlag(def, entry, true)
		servers[id] = entry

		files = append(files, BackupFile{Path: path, Raw: raw})
		formatted, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "register " + id, Files: files}, err
		}
		if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "register " + id, Files: files}, err
		}
		applied++
	}
	if applied == 0 {
		return 0, BackupEntry{}, fmt.Errorf("no selected harness config files found")
	}
	return applied, BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: "register " + id,
		Files: files,
	}, nil
}

func RemoveCustomOwnedFromHarnesses(id string) (int, BackupEntry, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		return 0, BackupEntry{}, fmt.Errorf("MCP id is required")
	}
	if IsOwned(id) {
		return 0, BackupEntry{}, fmt.Errorf("refusing to remove core owned MCP %q", id)
	}
	var files []BackupFile
	removed := 0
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
		if _, exists := servers[id]; !exists {
			continue
		}
		files = append(files, BackupFile{Path: path, Raw: raw})
		delete(servers, id)
		formatted, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return removed, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "remove " + id, Files: files}, err
		}
		if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
			return removed, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "remove " + id, Files: files}, err
		}
		removed++
	}
	return removed, BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: "remove " + id,
		Files: files,
	}, nil
}

func GetHarnessDiff(mcpID string) []HarnessDiffRow {
	rows := make([]HarnessDiffRow, 0, len(HarnessDefs))
	sigs := make([]string, 0, len(HarnessDefs))
	counts := map[string]int{}

	for _, def := range HarnessDefs {
		row := HarnessDiffRow{
			HarnessID: def.ID,
			Short:     def.Short,
		}
		sig := ""
		if raw, err := os.ReadFile(HarnessPath(def)); err == nil {
			var doc map[string]any
			if json.Unmarshal(raw, &doc) == nil {
				if servers, ok := doc["mcpServers"].(map[string]any); ok {
					if entry, ok := servers[mcpID].(map[string]any); ok {
						transport, target := detectTransportAndTarget(entry)
						args := extractStringSlice(entry["args"])
						enabled := entryEnabled(def, entry)
						row.Present = true
						row.Enabled = enabled
						row.Transport = transport
						row.Target = target
						row.Args = args
						argsJSON, _ := json.Marshal(args)
						sig = fmt.Sprintf("%t|%s|%s", enabled, target, string(argsJSON))
						counts[sig]++
					}
				}
			}
		}
		rows = append(rows, row)
		sigs = append(sigs, sig)
	}

	baseline := ""
	bestCount := 0
	for i, row := range rows {
		if !row.Present {
			continue
		}
		c := counts[sigs[i]]
		if c > bestCount {
			bestCount = c
			baseline = sigs[i]
		}
	}
	if bestCount > 0 {
		for i := range rows {
			if rows[i].Present && sigs[i] != baseline {
				rows[i].Differs = true
			}
		}
	}
	return rows
}

func SyncHarnessFrom(mcpID, sourceHarnessID string, targetHarnessIDs []string) (int, BackupEntry, error) {
	mcpID = strings.TrimSpace(mcpID)
	sourceHarnessID = strings.TrimSpace(sourceHarnessID)
	if mcpID == "" || sourceHarnessID == "" {
		return 0, BackupEntry{}, fmt.Errorf("mcpID and sourceHarnessID are required")
	}
	if len(targetHarnessIDs) == 0 {
		return 0, BackupEntry{}, fmt.Errorf("at least one target harness is required")
	}
	srcDef, ok := findDef(sourceHarnessID)
	if !ok {
		return 0, BackupEntry{}, fmt.Errorf("unknown source harness: %s", sourceHarnessID)
	}
	srcRaw, err := os.ReadFile(HarnessPath(srcDef))
	if err != nil {
		return 0, BackupEntry{}, err
	}
	var srcDoc map[string]any
	if err := json.Unmarshal(srcRaw, &srcDoc); err != nil {
		return 0, BackupEntry{}, err
	}
	srcServers, ok := srcDoc["mcpServers"].(map[string]any)
	if !ok {
		return 0, BackupEntry{}, fmt.Errorf("mcpServers missing in %s", HarnessPath(srcDef))
	}
	srcEntry, ok := srcServers[mcpID].(map[string]any)
	if !ok {
		return 0, BackupEntry{}, fmt.Errorf("MCP %q not found in source harness %q", mcpID, sourceHarnessID)
	}
	srcEnabled := entryEnabled(srcDef, srcEntry)

	seen := map[string]bool{sourceHarnessID: true}
	var targets []HarnessDef
	for _, tID := range targetHarnessIDs {
		if seen[tID] {
			continue
		}
		seen[tID] = true
		tDef, ok := findDef(tID)
		if !ok {
			return 0, BackupEntry{}, fmt.Errorf("unknown target harness: %s", tID)
		}
		targets = append(targets, tDef)
	}
	if len(targets) == 0 {
		return 0, BackupEntry{}, fmt.Errorf("no distinct target harnesses selected")
	}

	var files []BackupFile
	applied := 0
	for _, tDef := range targets {
		path := HarnessPath(tDef)
		raw, err := os.ReadFile(path)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "sync " + mcpID, Files: files}, err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "sync " + mcpID, Files: files}, err
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			servers = map[string]any{}
			doc["mcpServers"] = servers
		}
		cp := cloneMap(srcEntry)
		setEnabledFlag(tDef, cp, srcEnabled)
		servers[mcpID] = cp

		files = append(files, BackupFile{Path: path, Raw: raw})
		formatted, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "sync " + mcpID, Files: files}, err
		}
		if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
			return applied, BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "sync " + mcpID, Files: files}, err
		}
		applied++
	}
	if applied == 0 {
		return 0, BackupEntry{}, fmt.Errorf("no target harness config files found")
	}
	return applied, BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: fmt.Sprintf("sync %s from %s", mcpID, sourceHarnessID),
		Files: files,
	}, nil
}

func UpdateExternalEntry(mcpID, harnessID string, args []string, nonSecretEnv map[string]string) (BackupEntry, error) {
	mcpID = strings.TrimSpace(mcpID)
	harnessID = strings.TrimSpace(harnessID)
	if mcpID == "" {
		return BackupEntry{}, fmt.Errorf("mcpID is required")
	}
	for k := range nonSecretEnv {
		if strings.TrimSpace(k) == "" {
			return BackupEntry{}, fmt.Errorf("env key cannot be empty")
		}
		if isSecretKey(k) {
			return BackupEntry{}, fmt.Errorf("refusing to write secret env key %q", k)
		}
	}

	var defs []HarnessDef
	if harnessID == "" {
		defs = HarnessDefs
	} else {
		def, ok := findDef(harnessID)
		if !ok {
			return BackupEntry{}, fmt.Errorf("unknown harness: %s", harnessID)
		}
		defs = []HarnessDef{def}
	}

	var files []BackupFile
	updated := 0
	for _, def := range defs {
		path := HarnessPath(def)
		raw, err := os.ReadFile(path)
		if err != nil {
			if harnessID == "" {
				continue
			}
			return BackupEntry{}, err
		}
		var doc map[string]any
		if err := json.Unmarshal(raw, &doc); err != nil {
			if harnessID == "" {
				continue
			}
			return BackupEntry{}, err
		}
		servers, ok := doc["mcpServers"].(map[string]any)
		if !ok {
			if harnessID == "" {
				continue
			}
			return BackupEntry{}, fmt.Errorf("mcpServers missing in %s", path)
		}
		entry, ok := servers[mcpID].(map[string]any)
		if !ok {
			if harnessID == "" {
				continue
			}
			return BackupEntry{}, fmt.Errorf("MCP %q not found in harness %q", mcpID, harnessID)
		}

		if args != nil {
			if len(args) == 0 {
				delete(entry, "args")
			} else {
				cp := make([]string, len(args))
				copy(cp, args)
				entry["args"] = cp
			}
		}

		if len(nonSecretEnv) > 0 {
			envMap, ok := entry["env"].(map[string]any)
			if !ok || envMap == nil {
				envMap = map[string]any{}
			}
			for k, v := range nonSecretEnv {
				if isSecretKey(k) {
					continue
				}
				envMap[k] = v
			}
			entry["env"] = envMap
		}

		files = append(files, BackupFile{Path: path, Raw: raw})
		formatted, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "update " + mcpID, Files: files}, err
		}
		if err := config.AtomicWriteWithBackup(path, append(formatted, '\n')); err != nil {
			return BackupEntry{ID: fmt.Sprintf("bak_%d", config.NowSecs()), Label: "update " + mcpID, Files: files}, err
		}
		updated++
	}
	if updated == 0 {
		return BackupEntry{}, fmt.Errorf("MCP %q not found in any client config", mcpID)
	}
	return BackupEntry{
		ID:    fmt.Sprintf("bak_%d", config.NowSecs()),
		Label: "update " + mcpID,
		Files: files,
	}, nil
}
