package distiller

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/lustresense/harnsense/internal/adapters"
	"github.com/lustresense/harnsense/internal/brain"
	"github.com/lustresense/harnsense/internal/config"
	"github.com/lustresense/harnsense/internal/redact"
)

type Fact struct {
	Scope string `json:"scope"` // "user" | "memory"
	Text  string `json:"text"`
}

func DistillSession(cfg *config.Config, sess *adapters.NormalizedSession) int {
	var facts []Fact
	if cfg.Distiller.Mode == "openai_compatible" && cfg.Distiller.BaseURL != "" && cfg.Distiller.Model != "" {
		facts = distillRemote(cfg.Distiller, sess)
	}
	if len(facts) == 0 {
		facts = distillRuleBased(sess)
	}

	applied := 0
	for _, f := range facts {
		if f.Scope != "user" && f.Scope != "memory" {
			f.Scope = "memory"
		}
		cleanFact := redact.RedactSecrets(f.Text)
		if msg, err := brain.ApplyFactMutation(cfg.BrainDir(), f.Scope, cleanFact, "add"); err == nil {
			if strings.HasPrefix(msg, "Updated ") {
				applied++
			}
		}
	}
	return applied
}

func distillRuleBased(sess *adapters.NormalizedSession) []Fact {
	var out []Fact
	seen := make(map[string]bool)

	userTriggers := []string{
		"saya selalu", "gua selalu", "aku selalu", "i always", "i prefer", "preferensi saya",
		"jangan pernah", "never use", "selalu pakai", "always use", "ingat ya", "remember that",
	}
	memTriggers := []string{
		"keputusan:", "decision:", "arsitektur:", "endpoint:", "port ", "branch ",
		"sudah dipindah ke", "migrated to", "publisher:", "domain:",
	}

	for _, ev := range sess.Events {
		if ev.Role != "user" && ev.Role != "assistant" {
			continue
		}
		for _, line := range strings.Split(ev.Content, "\n") {
			t := strings.TrimSpace(line)
			if len(t) < 18 || len(t) > 220 {
				continue
			}
			lower := strings.ToLower(t)
			if ev.Role == "user" {
				for _, trig := range userTriggers {
					if strings.Contains(lower, trig) && !seen[lower] {
						seen[lower] = true
						out = append(out, Fact{Scope: "user", Text: t})
						break
					}
				}
			}
			for _, trig := range memTriggers {
				if strings.Contains(lower, trig) && !seen[lower] {
					seen[lower] = true
					out = append(out, Fact{Scope: "memory", Text: t})
					break
				}
			}
			if len(out) >= 5 {
				return out
			}
		}
	}
	return out
}

func distillRemote(dcfg config.DistillerConfig, sess *adapters.NormalizedSession) []Fact {
	var transcript strings.Builder
	for _, ev := range sess.Events {
		if ev.Role != "user" && ev.Role != "assistant" {
			continue
		}
		if transcript.Len() > 6000 {
			break
		}
		transcript.WriteString(ev.Role)
		transcript.WriteString(": ")
		transcript.WriteString(ev.Content)
		transcript.WriteByte('\n')
	}
	if transcript.Len() == 0 {
		return nil
	}

	prompt := `Extract up to 3 durable, concise facts from this AI coding session.
Return ONLY a JSON array of objects: [{"scope":"user"|"memory","text":"concise fact"}].
Use "user" for stable owner preferences/constraints, "memory" for project architecture/decisions. Never include secrets.
Session:
` + transcript.String()

	body, err := json.Marshal(map[string]any{
		"model": dcfg.Model,
		"messages": []map[string]string{
			{"role": "system", "content": "You are a strict JSON fact extractor."},
			{"role": "user", "content": prompt},
		},
		"temperature": 0.1,
	})
	if err != nil {
		return nil
	}

	parsedURL, uerr := url.Parse(dcfg.BaseURL)
	if uerr != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil
	}
	endpoint := strings.TrimRight(dcfg.BaseURL, "/") + "/chat/completions"
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/json")
	if dcfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+dcfg.APIKey)
	}
	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var parsed struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 2*1024*1024)).Decode(&parsed); err != nil || len(parsed.Choices) == 0 {
		return nil
	}
	raw := strings.TrimSpace(parsed.Choices[0].Message.Content)
	s := strings.Index(raw, "[")
	e := strings.LastIndex(raw, "]")
	if s < 0 || e <= s {
		return nil
	}
	var facts []Fact
	if err := json.Unmarshal([]byte(raw[s:e+1]), &facts); err != nil {
		return nil
	}
	return facts
}
