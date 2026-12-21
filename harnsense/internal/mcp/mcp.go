package mcp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/db"
	"github.com/lustresense/harnsense/internal/embed"
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

type rpcResponse struct {
	JSONRPC string    `json:"jsonrpc"`
	ID      any       `json:"id,omitempty"`
	Result  any       `json:"result,omitempty"`
	Error   *rpcError `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func ServeStdio(cfg *config.Config) error {
	return Serve(cfg, os.Stdin, os.Stdout)
}

func Serve(cfg *config.Config, r io.Reader, w io.Writer) error {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 4*1024*1024)
	enc := json.NewEncoder(w)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(line) == 0 {
			continue
		}
		var req rpcRequest
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		// Notifications have nil ID
		if req.ID == nil && (req.Method == "notifications/initialized" || req.Method == "notifications/cancelled") {
			continue
		}
		resp := handleRequest(cfg, &req)
		if resp != nil {
			_ = enc.Encode(resp)
		}
	}
	return scanner.Err()
}

func handleRequest(cfg *config.Config, req *rpcRequest) *rpcResponse {
	switch req.Method {
	case "initialize":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"protocolVersion": "2024-11-05",
				"capabilities": map[string]any{
					"tools": map[string]any{},
				},
				"serverInfo": map[string]any{
					"name":    "harnsense",
					"version": config.Version,
				},
			},
		}
	case "ping":
		return &rpcResponse{JSONRPC: "2.0", ID: req.ID, Result: map[string]any{}}
	case "tools/list":
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"tools": toolDefinitions(),
			},
		}
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(req.Params, &p); err != nil {
			return &rpcResponse{
				JSONRPC: "2.0",
				ID:      req.ID,
				Error:   &rpcError{Code: -32602, Message: "invalid params: " + err.Error()},
			}
		}
		text, isErr := dispatchTool(cfg, p.Name, p.Arguments)
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Result: map[string]any{
				"content": []map[string]any{
					{"type": "text", "text": text},
				},
				"isError": isErr,
			},
		}
	default:
		if req.ID == nil {
			return nil
		}
		return &rpcResponse{
			JSONRPC: "2.0",
			ID:      req.ID,
			Error:   &rpcError{Code: -32601, Message: "method not found: " + req.Method},
		}
	}
}

func toolDefinitions() []map[string]any {
	return []map[string]any{
		{
			"name":        "memory_search",
			"description": "Hybrid lexical (FTS5 BM25) + semantic vector search across all AI harness sessions stored in HarnSense hub.db.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"query":   map[string]any{"type": "string", "description": "Search query (keywords or semantic concept)"},
					"topic":   map[string]any{"type": "string", "description": "Optional topic filter (e.g. pa, gestouch, harn)"},
					"harness": map[string]any{"type": "string", "description": "Optional harness filter (claude_code, agy, omp)"},
					"mode":    map[string]any{"type": "string", "enum": []string{"hybrid", "lexical", "semantic"}},
					"limit":   map[string]any{"type": "integer", "default": 8},
				},
				"required": []string{"query"},
			},
		},
		{
			"name":        "memory_read",
			"description": "Read a stored session transcript from HarnSense hub.db by session_id.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session_id": map[string]any{"type": "string"},
					"turn_start": map[string]any{"type": "integer"},
					"turn_end":   map[string]any{"type": "integer"},
					"max_chars":  map[string]any{"type": "integer", "default": 12000},
				},
				"required": []string{"session_id"},
			},
		},
		{
			"name":        "sessions_list",
			"description": "List recent AI coding sessions across harnesses with topics and state.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"topic":   map[string]any{"type": "string"},
					"harness": map[string]any{"type": "string"},
					"state":   map[string]any{"type": "string"},
					"limit":   map[string]any{"type": "integer", "default": 20},
				},
			},
		},
		{
			"name":        "memory_tag",
			"description": "Manually assign and lock a topic tag on a session.",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"session_id": map[string]any{"type": "string"},
					"topic":      map[string]any{"type": "string"},
				},
				"required": []string{"session_id", "topic"},
			},
		},
		{
			"name":        "memory_remember",
			"description": "Add, replace, or remove a curated fact in Hermes Brain (USER.md or MEMORY.md; SOUL.md is manual-only).",
			"inputSchema": map[string]any{
				"type": "object",
				"properties": map[string]any{
					"fact":   map[string]any{"type": "string"},
					"scope":  map[string]any{"type": "string", "enum": []string{"memory", "user"}, "default": "memory"},
					"action": map[string]any{"type": "string", "enum": []string{"add", "replace", "remove"}, "default": "add"},
				},
				"required": []string{"fact"},
			},
		},
	}
}

func dispatchTool(cfg *config.Config, name string, args map[string]any) (string, bool) {
	strArg := func(k string) string {
		if v, ok := args[k].(string); ok {
			return v
		}
		return ""
	}
	intArg := func(k string, def int) int {
		if v, ok := args[k].(float64); ok {
			return int(v)
		}
		return def
	}

	switch name {
	case "memory_search":
		hub, err := db.Open(cfg.DBPath())
		if err != nil {
			return "DB error: " + err.Error(), true
		}
		defer hub.Close()
		emb := embed.New(cfg.Embeddings)
		hits, err := hub.SearchHybrid(strArg("query"), strArg("topic"), strArg("harness"), strArg("mode"), intArg("limit", 8), emb)
		if err != nil {
			return "Search error: " + err.Error(), true
		}
		b, _ := json.MarshalIndent(hits, "", "  ")
		return string(b), false

	case "memory_read":
		hub, err := db.Open(cfg.DBPath())
		if err != nil {
			return "DB error: " + err.Error(), true
		}
		defer hub.Close()
		txt, err := hub.ReadSessionTranscript(strArg("session_id"), intArg("turn_start", 0), intArg("turn_end", 0), intArg("max_chars", 12000))
		if err != nil {
			return err.Error(), true
		}
		return txt, false

	case "sessions_list":
		hub, err := db.Open(cfg.DBPath())
		if err != nil {
			return "DB error: " + err.Error(), true
		}
		defer hub.Close()
		list, err := hub.ListSessions(strArg("topic"), strArg("harness"), strArg("state"), intArg("limit", 20))
		if err != nil {
			return err.Error(), true
		}
		b, _ := json.MarshalIndent(list, "", "  ")
		return string(b), false

	case "memory_tag":
		hub, err := db.Open(cfg.DBPath())
		if err != nil {
			return "DB error: " + err.Error(), true
		}
		defer hub.Close()
		if err := hub.SetSessionTopic(strArg("session_id"), strArg("topic"), 1.0, "manual", true); err != nil {
			return err.Error(), true
		}
		return fmt.Sprintf("Tagged session %s with #%s (manual_lock=1)", strArg("session_id"), strArg("topic")), false

	case "memory_remember":
		msg, err := brain.ApplyFactMutation(cfg.BrainDir(), strArg("scope"), strArg("fact"), strArg("action"))
		if err != nil {
			return err.Error(), true
		}
		return msg, false

	default:
		return "unknown tool: " + name, true
	}
}
