package classifier

import (
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/lustresense/harnsense/internal/embed"
	"github.com/pelletier/go-toml/v2"
)

type TopicRule struct {
	Slug        string   `toml:"slug"`
	Name        string   `toml:"name"`
	Description string   `toml:"description"`
	PathHints   []string `toml:"path_hints"`
	Keywords    []string `toml:"keywords"`
}

type TopicsFile struct {
	Topics []TopicRule `toml:"topics"`
}

type Classification struct {
	Slug       string
	Confidence float64
	Source     string // "path_rule" | "lexicon" | "semantic" | "fallback"
}

func DefaultTopics() []TopicRule {
	return []TopicRule{
		{
			Slug:        "pa",
			Name:        "Proyek Akhir / Skripsi",
			Description: "Final project, thesis, academic research, sketchbook universe, hitl momo",
			PathHints:   []string{"skripsi", "proyek-akhir", "hitl-momo", "sketchbook"},
			Keywords:    []string{"skripsi", "proyek akhir", "hitl", "momo", "dosen", "bab 1", "bab 2", "bab 3", "jurnal"},
		},
		{
			Slug:        "gestouch",
			Name:        "Gestouch",
			Description: "Windows precision trackpad gesture engine, HID input, Rust/Go native desktop gesture app",
			PathHints:   []string{"gestouch"},
			Keywords:    []string{"gestouch", "trackpad", "touchpad", "gesture", "hid", "precision touchpad"},
		},
		{
			Slug:        "snapgent",
			Name:        "Snapgent",
			Description: "Snapshot and agent automation tooling, visual capture, workflow automation",
			PathHints:   []string{"snapgent"},
			Keywords:    []string{"snapgent", "snapshot agent", "screenshot agent"},
		},
		{
			Slug:        "kuliah-genai",
			Name:        "Kuliah GenAI",
			Description: "Generative AI coursework, LLM lectures, RAG, prompting, fine-tuning assignments",
			PathHints:   []string{"kuliah", "genai", "tugas"},
			Keywords:    []string{"kuliah", "genai", "generative ai", "tugas", "uts", "uas", "matkul", "rag"},
		},
		{
			Slug:        "harn",
			Name:        "HarnSense / Lustresense Suite",
			Description: "HarnSense, HARN, MCPSense, BridgeSense, MCP servers, Hermes Brain, SQLite FTS5 session hub",
			PathHints:   []string{"harn", "harnsense", "mcpsense", "bridgesense", "lustresense"},
			Keywords:    []string{"harn", "harnsense", "mcpsense", "bridgesense", "hermes brain", "mcp", "junction", "fts5", "lustresense"},
		},
		{
			Slug:        "general",
			Name:        "General",
			Description: "General engineering, utilities, and miscellaneous conversations",
		},
	}
}

func LoadOrInitTopics(path string) []TopicRule {
	raw, err := os.ReadFile(path)
	if err == nil {
		var tf TopicsFile
		if toml.Unmarshal(raw, &tf) == nil && len(tf.Topics) > 0 {
			return tf.Topics
		}
	}
	defaults := DefaultTopics()
	_ = os.MkdirAll(filepath.Dir(path), 0o755)
	if out, err := toml.Marshal(TopicsFile{Topics: defaults}); err == nil {
		_ = os.WriteFile(path, out, 0o644)
	}
	return defaults
}

func Classify(cwd, title, sampleText string, topics []TopicRule, emb *embed.Embedder) Classification {
	// Stage 1: path_rule (0.96)
	lowerCwd := strings.ToLower(cwd)
	if lowerCwd != "" {
		for _, t := range topics {
			for _, hint := range t.PathHints {
				h := strings.ToLower(strings.TrimSpace(hint))
				if h != "" && strings.Contains(lowerCwd, h) {
					return Classification{Slug: t.Slug, Confidence: 0.96, Source: "path_rule"}
				}
			}
		}
	}

	// Stage 2: lexicon
	haystack := strings.ToLower(title + "\n" + sampleText)
	bestSlug := ""
	bestScore := 0
	for _, t := range topics {
		if t.Slug == "general" {
			continue
		}
		score := 0
		for _, kw := range t.Keywords {
			k := strings.ToLower(strings.TrimSpace(kw))
			if k != "" && strings.Contains(haystack, k) {
				score++
			}
		}
		if score > bestScore {
			bestScore = score
			bestSlug = t.Slug
		}
	}
	if bestScore > 0 && bestSlug != "" {
		conf := math.Min(0.92, 0.55+float64(bestScore)*0.12)
		return Classification{Slug: bestSlug, Confidence: conf, Source: "lexicon"}
	}

	// Stage 3: semantic (>= 0.22)
	if emb != nil && strings.TrimSpace(haystack) != "" {
		docVec := emb.Embed(haystack)
		var bestSim float32
		var semSlug string
		for _, t := range topics {
			if t.Slug == "general" {
				continue
			}
			desc := t.Name + " " + t.Description + " " + strings.Join(t.Keywords, " ")
			tVec := emb.Embed(desc)
			sim := embed.Cosine(docVec, tVec)
			if sim > bestSim {
				bestSim = sim
				semSlug = t.Slug
			}
		}
		if bestSim >= 0.22 && semSlug != "" {
			return Classification{Slug: semSlug, Confidence: float64(bestSim), Source: "semantic"}
		}
	}

	return Classification{Slug: "general", Confidence: 0.40, Source: "fallback"}
}
