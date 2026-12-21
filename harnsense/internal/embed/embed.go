package embed

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"math"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode"

	"github.com/lustresense/harnsense/internal/config"
)

const Dim = 384

type Embedder struct {
	cfg    config.EmbeddingsConfig
	client *http.Client
}

func New(cfg config.EmbeddingsConfig) *Embedder {
	return &Embedder{
		cfg:    cfg,
		client: &http.Client{Timeout: 8 * time.Second},
	}
}

func (e *Embedder) ModelName() string {
	if e.cfg.Mode == "openai_compatible" && e.cfg.Model != "" {
		return e.cfg.Model
	}
	return "hashed-multilingual-384"
}

func (e *Embedder) Embed(text string) []float32 {
	if e.cfg.Mode == "openai_compatible" && e.cfg.BaseURL != "" && e.cfg.Model != "" {
		if vec, ok := e.embedRemote(text); ok && len(vec) > 0 {
			return vec
		}
	}
	return HashEmbed384(text)
}

func (e *Embedder) embedRemote(text string) ([]float32, bool) {
	parsedURL, uerr := url.Parse(e.cfg.BaseURL)
	if uerr != nil || (parsedURL.Scheme != "http" && parsedURL.Scheme != "https") {
		return nil, false
	}
	endpoint := strings.TrimRight(e.cfg.BaseURL, "/") + "/embeddings"
	payload := map[string]any{
		"model": e.cfg.Model,
		"input": text,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, false
	}
	req, err := http.NewRequest(http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	if e.cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+e.cfg.APIKey)
	}
	resp, err := e.client.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, false
	}
	var parsed struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 4*1024*1024)).Decode(&parsed); err != nil || len(parsed.Data) == 0 {
		return nil, false
	}
	vec := parsed.Data[0].Embedding
	l2Normalize(vec)
	return vec, true
}

// HashEmbed384 implements exact 384-dim FNV-1a signed feature hashing matching HARN Rust.
func HashEmbed384(text string) []float32 {
	vec := make([]float32, Dim)
	tokens := tokenize(text)
	if len(tokens) == 0 {
		return vec
	}

	for i, tok := range tokens {
		addFeature(vec, "w:"+tok, 2.0)

		runes := []rune(tok)
		if len(runes) >= 3 {
			for j := 0; j <= len(runes)-3; j++ {
				addFeature(vec, "c3:"+string(runes[j:j+3]), 1.0)
			}
		}
		if len(runes) >= 4 {
			for j := 0; j <= len(runes)-4; j++ {
				addFeature(vec, "c4:"+string(runes[j:j+4]), 0.8)
			}
		}
		if i+1 < len(tokens) {
			addFeature(vec, "b:"+tok+"_"+tokens[i+1], 1.5)
		}
	}

	l2Normalize(vec)
	return vec
}

func tokenize(text string) []string {
	var tokens []string
	var cur strings.Builder
	for _, r := range strings.ToLower(text) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' {
			cur.WriteRune(r)
		} else if cur.Len() > 0 {
			tok := cur.String()
			if len(tok) >= 2 {
				tokens = append(tokens, tok)
			}
			cur.Reset()
		}
	}
	if cur.Len() > 0 {
		tok := cur.String()
		if len(tok) >= 2 {
			tokens = append(tokens, tok)
		}
	}
	return tokens
}

func fnv1a64(s string) uint64 {
	var h uint64 = 0xcbf29ce484222325
	for i := 0; i < len(s); i++ {
		h ^= uint64(s[i])
		h *= 0x100000001b3
	}
	return h
}

func addFeature(vec []float32, feat string, weight float32) {
	h := fnv1a64(feat)
	idx := int(h % Dim)
	if (h>>63)&1 == 0 {
		vec[idx] += weight
	} else {
		vec[idx] -= weight
	}
}

func l2Normalize(vec []float32) {
	var sum float64
	for _, v := range vec {
		sum += float64(v) * float64(v)
	}
	norm := math.Sqrt(sum)
	if norm > 1e-9 {
		inv := float32(1.0 / norm)
		for i := range vec {
			vec[i] *= inv
		}
	}
}

func Cosine(a, b []float32) float32 {
	n := len(a)
	if len(b) < n {
		n = len(b)
	}
	var dot float32
	for i := 0; i < n; i++ {
		dot += a[i] * b[i]
	}
	return dot
}

func EncodeF32LE(vec []float32) []byte {
	buf := make([]byte, len(vec)*4)
	for i, v := range vec {
		binary.LittleEndian.PutUint32(buf[i*4:], math.Float32bits(v))
	}
	return buf
}

func DecodeF32LE(buf []byte) []float32 {
	n := len(buf) / 4
	vec := make([]float32, n)
	for i := 0; i < n; i++ {
		vec[i] = math.Float32frombits(binary.LittleEndian.Uint32(buf[i*4:]))
	}
	return vec
}
