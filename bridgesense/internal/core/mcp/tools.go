package mcp

import (
	"context"
	"devbridge/internal/core/config"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"path/filepath"
	"strings"
	"time"
)

func (h *Handler) callTool(ctx context.Context, sess *sessionState, name string, args map[string]any) (string, bool) {
	mode := config.ModeSafe
	if h.getMode != nil {
		mode = h.getMode()
	}

	writeOps := map[string]bool{
		"fs_write": true, "fs_patch": true, "cmd_run": true,
		"dev_start": true, "dev_restart": true,
	}
	if mode == config.ModeSafe && writeOps[name] {
		if h.onActivity != nil {
			h.onActivity(sess.info.SessionID, name, "blocked in SAFE mode (switch to YOLO/AUTO to allow writes)")
		}
		return fmt.Sprintf("Action %q requires YOLO or AUTO mode. Switch mode in DevBridge UI/TUI and retry.", name), true
	}

	notify := func(summary string) {
		if h.onActivity != nil {
			h.onActivity(sess.info.SessionID, name, summary)
		}
	}

	if name == "doors_list" {
		doors := h.ListOpenDoors(sess.jail.Root)
		notify(fmt.Sprintf("listed %d open door(s)", len(doors)))
		b, _ := json.MarshalIndent(map[string]any{
			"default_project": sess.jail.Root,
			"open_doors":      doors,
		}, "", "  ")
		return string(b), false
	}

	if name == "door_claim" {
		doorArg := strArg(args, "door")
		leaseTok, info, err := h.ClaimDoor(sess, doorArg)
		if err != nil {
			notify("door_claim denied: " + err.Error())
			return err.Error(), true
		}
		notify("claimed exclusive lock on door [" + info.Name + "]")
		b, _ := json.MarshalIndent(map[string]any{
			"door":        info.Name,
			"path":        info.Path,
			"lease_token": leaseTok,
			"ttl_minutes": int(doorLeaseTTL.Minutes()),
			"note":        "Pass both door and lease_token on subsequent calls. Other sessions/tabs are blocked from entering this door until released.",
		}, "", "  ")
		return string(b), false
	}

	if name == "door_release" {
		doorArg := strArg(args, "door")
		leaseTok := strArg(args, "lease_token")
		if err := h.ReleaseDoor(doorArg, leaseTok); err != nil {
			notify("door_release denied: " + err.Error())
			return err.Error(), true
		}
		notify("released exclusive lock on door [" + doorArg + "]")
		return fmt.Sprintf("Released door %q", doorArg), false
	}

	doorArg := strArg(args, "door")
	leaseTok := strArg(args, "lease_token")
	j, writeMu, activeDoor, doorErr := h.resolveDoorJail(sess, doorArg, leaseTok)
	if doorErr != nil {
		notify("blocked door " + fallback(doorArg, "default"))
		return doorErr.Error(), true
	}
	if writeOps[name] && writeMu != nil {
		writeMu.Lock()
		defer writeMu.Unlock()
	}

	switch name {
	case "project_info":
		notify("checked project info [" + activeDoor + "]")
		b, _ := json.MarshalIndent(map[string]any{
			"door":         activeDoor,
			"project_name": filepath.Base(j.Root),
			"project_root": j.Root,
			"mode":         string(mode),
			"open_doors":   h.ListOpenDoors(sess.jail.Root),
			"dev_servers":  h.devMgr.List(),
		}, "", "  ")
		return string(b), false

	case "fs_list":
		sub := strArg(args, "path")
		maxN := intArg(args, "max_entries", 200)
		entries, err := j.ListFiles(sub, maxN)
		if err != nil {
			return err.Error(), true
		}
		notify("listed files in " + fallback(sub, "."))
		b, _ := json.MarshalIndent(entries, "", "  ")
		return string(b), false

	case "fs_read":
		p := strArg(args, "path")
		s := intArg(args, "start_line", 1)
		e := intArg(args, "end_line", 0)
		content, total, err := j.ReadFile(p, s, e)
		if err != nil {
			return err.Error(), true
		}
		notify("read " + p)
		return fmt.Sprintf("File: %s (total lines: %d)\n%s", p, total, content), false

	case "fs_write":
		p := strArg(args, "path")
		content := strArg(args, "content")
		if err := j.WriteFile(p, content); err != nil {
			return err.Error(), true
		}
		notify("wrote " + p)
		return fmt.Sprintf("Wrote %d bytes to %s", len(content), p), false

	case "fs_patch":
		p := strArg(args, "path")
		oldStr := strArg(args, "old_text")
		newStr := strArg(args, "new_text")
		all := boolArg(args, "replace_all")
		n, err := j.PatchFile(p, oldStr, newStr, all)
		if err != nil {
			return err.Error(), true
		}
		notify(fmt.Sprintf("patched %s (%d replacement)", p, n))
		return fmt.Sprintf("Patched %s (%d occurrence(s) replaced)", p, n), false

	case "fs_search":
		q := strArg(args, "query")
		maxM := intArg(args, "max_matches", 50)
		matches, err := j.Search(q, maxM)
		if err != nil {
			return err.Error(), true
		}
		notify("searched " + q)
		b, _ := json.MarshalIndent(matches, "", "  ")
		return string(b), false

	case "cmd_run":
		cmdStr := strArg(args, "command")
		sec := intArg(args, "timeout_seconds", 60)
		res, err := j.RunCommand(ctx, cmdStr, time.Duration(sec)*time.Second)
		if err != nil {
			return err.Error(), true
		}
		notify("ran command: " + truncate(cmdStr, 40))
		b, _ := json.MarshalIndent(res, "", "  ")
		return string(b), res.ExitCode != 0

	case "dev_start":
		srvName := strArg(args, "name")
		cmdStr := strArg(args, "command")
		portHint := intArg(args, "port", 0)
		info, err := h.devMgr.Start(srvName, j.Root, cmdStr, portHint)
		if err != nil {
			return err.Error(), true
		}
		notify("started dev server " + srvName)
		b, _ := json.MarshalIndent(info, "", "  ")
		return string(b), false

	case "dev_logs":
		srvName := strArg(args, "name")
		tail := intArg(args, "tail", 100)
		lines, err := h.devMgr.Logs(srvName, tail)
		if err != nil {
			return err.Error(), true
		}
		return strings.Join(lines, "\n"), false

	case "dev_stop":
		srvName := strArg(args, "name")
		if err := h.devMgr.Stop(srvName); err != nil {
			return err.Error(), true
		}
		notify("stopped dev server " + srvName)
		return "Stopped " + srvName, false

	case "dev_restart":
		srvName := strArg(args, "name")
		info, err := h.devMgr.Restart(srvName)
		if err != nil {
			return err.Error(), true
		}
		notify("restarted dev server " + srvName)
		b, _ := json.MarshalIndent(info, "", "  ")
		return string(b), false

	default:
		return errors.New("unknown tool: " + name).Error(), true
	}
}

func toolDefinitions() []map[string]any {
	doorProp := map[string]any{"type": "string", "description": "Optional open door slug from doors_list to work in another folder concurrently."}
	leaseProp := map[string]any{"type": "string", "description": "Exclusive lease_token returned by door_claim to access a leased door without cross-session collision."}
	return []map[string]any{
		{"name": "doors_list", "description": "List all currently open BridgeSense doors and whether each door is available or in_use by another session.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{}}},
		{"name": "door_claim", "description": "Exclusively claim an available open door (or auto-pick an available door) so other tabs/sessions are blocked from entering it. Returns a secret lease_token.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"door": doorProp}}},
		{"name": "door_release", "description": "Release your exclusive lease on a door so other sessions can use it.", "inputSchema": map[string]any{"type": "object", "required": []string{"door", "lease_token"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp}}},
		{"name": "project_info", "description": "Get bound project name, open doors, mode, and running dev servers.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"door": doorProp, "lease_token": leaseProp}}},
		{"name": "fs_list", "description": "List files inside the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "path": map[string]any{"type": "string"}, "max_entries": map[string]any{"type": "integer"}}}},
		{"name": "fs_read", "description": "Read a text file inside the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"path"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "path": map[string]any{"type": "string"}, "start_line": map[string]any{"type": "integer"}, "end_line": map[string]any{"type": "integer"}}}},
		{"name": "fs_write", "description": "Create or atomically overwrite a file inside the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"path", "content"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "path": map[string]any{"type": "string"}, "content": map[string]any{"type": "string"}}}},
		{"name": "fs_patch", "description": "Replace a target text snippet inside a file in the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"path", "old_text", "new_text"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "path": map[string]any{"type": "string"}, "old_text": map[string]any{"type": "string"}, "new_text": map[string]any{"type": "string"}, "replace_all": map[string]any{"type": "boolean"}}}},
		{"name": "fs_search", "description": "Search text across files in the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"query"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "query": map[string]any{"type": "string"}, "max_matches": map[string]any{"type": "integer"}}}},
		{"name": "cmd_run", "description": "Run a short build/test command inside the bound project root or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"command"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "command": map[string]any{"type": "string"}, "timeout_seconds": map[string]any{"type": "integer"}}}},
		{"name": "dev_start", "description": "Start a long-running local dev server asynchronously inside the bound project or specified open door.", "inputSchema": map[string]any{"type": "object", "required": []string{"name", "command"}, "properties": map[string]any{"door": doorProp, "lease_token": leaseProp, "name": map[string]any{"type": "string"}, "command": map[string]any{"type": "string"}, "port": map[string]any{"type": "integer"}}}},
		{"name": "dev_logs", "description": "Read recent log lines from a managed dev server.", "inputSchema": map[string]any{"type": "object", "required": []string{"name"}, "properties": map[string]any{"name": map[string]any{"type": "string"}, "tail": map[string]any{"type": "integer"}}}},
		{"name": "dev_stop", "description": "Stop a managed dev server and its entire process tree.", "inputSchema": map[string]any{"type": "object", "required": []string{"name"}, "properties": map[string]any{"name": map[string]any{"type": "string"}}}},
		{"name": "dev_restart", "description": "Restart a managed dev server.", "inputSchema": map[string]any{"type": "object", "required": []string{"name"}, "properties": map[string]any{"name": map[string]any{"type": "string"}}}},
	}
}

func writeRPC(w http.ResponseWriter, sessionID string, resp jsonRPCResponse) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Mcp-Session-Id", sessionID)
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(resp)
}

func strArg(m map[string]any, key string) string {
	if v, ok := m[key].(string); ok {
		return v
	}
	return ""
}

func intArg(m map[string]any, key string, def int) int {
	if v, ok := m[key].(float64); ok {
		return int(v)
	}
	return def
}

func boolArg(m map[string]any, key string) bool {
	if v, ok := m[key].(bool); ok {
		return v
	}
	return false
}

func fallback(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func truncate(s string, max int) string {
	if len(s) <= max {
		return s
	}
	return s[:max] + "..."
}

// isAllowedOrigin parses the Origin header with net/url and allows only https:// origins
// or exact loopback http:// origins (localhost, 127.0.0.1, ::1), blocking spoofs like http://localhost.evil.com.
func isAllowedOrigin(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme == "" || u.Host == "" {
		return false
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		return true
	case "http":
		host := strings.ToLower(u.Hostname())
		return host == "localhost" || host == "127.0.0.1" || host == "::1"
	default:
		return false
	}
}
