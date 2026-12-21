package redact

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"regexp"
	"sync"

	"github.com/klauspost/compress/zstd"
	"github.com/lustresense/harnsense/internal/config"
)

type SanitizedResult struct {
	Text        string
	OriginalLen int
	Truncated   bool
}

type RawBlob struct {
	Compressed   []byte
	OriginalSize int
	Sha256       string
}

type secretRule struct {
	re          *regexp.Regexp
	replacement string
}

var (
	secretRules = []secretRule{
		{regexp.MustCompile(`sk-ant-[A-Za-z0-9_\-]{16,}`), "[REDACTED_ANTHROPIC_KEY]"},
		{regexp.MustCompile(`sk-proj-[A-Za-z0-9_\-]{16,}`), "[REDACTED_OPENAI_KEY]"},
		{regexp.MustCompile(`\bsk-[A-Za-z0-9]{20,}\b`), "[REDACTED_API_KEY]"},
		{regexp.MustCompile(`AIza[0-9A-Za-z_\-]{30,}`), "[REDACTED_GOOGLE_KEY]"},
		{regexp.MustCompile(`gh[pousr]_[A-Za-z0-9]{20,}`), "[REDACTED_GITHUB_TOKEN]"},
		{regexp.MustCompile(`github_pat_[A-Za-z0-9_]{20,}`), "[REDACTED_GITHUB_PAT]"},
		{regexp.MustCompile(`xox[baprs]-[0-9A-Za-z-]{10,}`), "[REDACTED_SLACK_TOKEN]"},
		{regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`), "[REDACTED_AWS_KEY]"},
		{regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9\-._~+/]+=*`), "Bearer [REDACTED_TOKEN]"},
		{regexp.MustCompile(`eyJ[A-Za-z0-9_\-]{10,}\.eyJ[A-Za-z0-9_\-]{10,}\.[A-Za-z0-9_\-]{10,}`), "[REDACTED_JWT]"},
		{regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:API_KEY|SECRET|TOKEN|PASSWORD|PASSWD|PRIVATE_KEY)[A-Z0-9_]*)\s*[:=]\s*["']?([^\s"']{8,})["']?`), "$1=[REDACTED]"},
		{regexp.MustCompile(`(?s)-----BEGIN [A-Z ]+PRIVATE KEY-----.*?-----END [A-Z ]+PRIVATE KEY-----`), "[REDACTED_PRIVATE_KEY]"},
		{regexp.MustCompile(`data:image/[a-zA-Z0-9.+-]+;base64,[A-Za-z0-9+/=]{200,}`), "[REDACTED_BASE64_IMAGE]"},
	}

	zstdEncOnce sync.Once
	zstdEnc     *zstd.Encoder
	zstdDecOnce sync.Once
	zstdDec     *zstd.Decoder
)

func Sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func RedactSecrets(input string) string {
	out := input
	for _, r := range secretRules {
		out = r.re.ReplaceAllString(out, r.replacement)
	}
	return out
}

func SanitizeAndTrim(role, raw string, ret *config.RetentionConfig) SanitizedResult {
	redacted := RedactSecrets(raw)
	runes := []rune(redacted)
	origLen := len(runes)

	if role == "tool_result" || role == "tool_call" {
		maxTool := 4096
		ht := 1536
		if ret != nil {
			if ret.MaxToolOutputChars > 0 {
				maxTool = ret.MaxToolOutputChars
			}
			if ret.ToolHeadTailChars > 0 {
				ht = ret.ToolHeadTailChars
			}
		}
		if origLen > maxTool {
			if ht*2 >= origLen {
				ht = maxTool / 2
			}
			head := string(runes[:ht])
			tail := string(runes[origLen-ht:])
			digest := Sha256Hex([]byte(redacted))[:12]
			trimmed := fmt.Sprintf("%s\n\n... [TRUNCATED %d chars | sha256:%s] ...\n\n%s", head, origLen-ht*2, digest, tail)
			return SanitizedResult{Text: trimmed, OriginalLen: origLen, Truncated: true}
		}
		return SanitizedResult{Text: redacted, OriginalLen: origLen, Truncated: false}
	}

	maxUA := 65536
	if ret != nil && ret.MaxUserAssistantChars > 0 {
		maxUA = ret.MaxUserAssistantChars
	}
	if origLen > maxUA {
		trimmed := string(runes[:maxUA]) + fmt.Sprintf("\n... [TRUNCATED %d chars]", origLen-maxUA)
		return SanitizedResult{Text: trimmed, OriginalLen: origLen, Truncated: true}
	}
	return SanitizedResult{Text: redacted, OriginalLen: origLen, Truncated: false}
}

func CompressRawBlob(rawLine string, ret *config.RetentionConfig) *RawBlob {
	maxBytes := 262144
	if ret != nil && ret.MaxRawBlobBytes > 0 {
		maxBytes = ret.MaxRawBlobBytes
	}
	rawBytes := []byte(rawLine)
	if len(rawBytes) == 0 || len(rawBytes) > maxBytes {
		return nil
	}
	zstdEncOnce.Do(func() {
		zstdEnc, _ = zstd.NewWriter(nil, zstd.WithEncoderLevel(zstd.SpeedDefault))
	})
	if zstdEnc == nil {
		return nil
	}
	compressed := zstdEnc.EncodeAll(rawBytes, make([]byte, 0, len(rawBytes)/2))
	return &RawBlob{
		Compressed:   compressed,
		OriginalSize: len(rawBytes),
		Sha256:       Sha256Hex(rawBytes),
	}
}

func DecompressRawBlob(compressed []byte) ([]byte, error) {
	zstdDecOnce.Do(func() {
		zstdDec, _ = zstd.NewReader(nil)
	})
	if zstdDec == nil {
		return nil, fmt.Errorf("zstd decoder unavailable")
	}
	return zstdDec.DecodeAll(compressed, nil)
}
