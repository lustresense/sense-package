package jail

import (
	"bufio"
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const (
	MaxReadBytes   = 256 * 1024
	MaxWriteBytes  = 2 * 1024 * 1024
	MaxOutputBytes = 64 * 1024 // 64 KB
)

var ErrSandboxViolation = errors.New("403 sandbox violation")
var errStopWalk = errors.New("stop walk")

var reservedWinNames = map[string]bool{
	"CON": true, "PRN": true, "AUX": true, "NUL": true,
	"COM1": true, "COM2": true, "COM3": true, "COM4": true, "COM5": true,
	"COM6": true, "COM7": true, "COM8": true, "COM9": true,
	"LPT1": true, "LPT2": true, "LPT3": true, "LPT4": true, "LPT5": true,
	"LPT6": true, "LPT7": true, "LPT8": true, "LPT9": true,
}

var ignoredDirs = map[string]bool{
	".git": true, "node_modules": true, "dist": true, "build": true,
	"target": true, ".next": true, ".cache": true, "__pycache__": true,
}

var dangerousCmdPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\brm\s+-[a-z]*r[a-z]*f[a-z]*\s+(/|~|\$HOME|\.\.)`),
	regexp.MustCompile(`(?i)\brm\s+-[a-z]*f[a-z]*r[a-z]*\s+(/|~|\$HOME|\.\.)`),
	regexp.MustCompile(`(?i)\b(mkfs|fdisk|parted|diskpart|shutdown|reboot|poweroff|halt)\b`),
	regexp.MustCompile(`(?i)\bdd\s+if=`),
	regexp.MustCompile(`(?i)\b(reg\s+delete|bcdedit|format\s+[a-z]:)\b`),
}

// sensitivePathPatterns blocks accidental or prompt-injected access to host credentials
// outside the bound project directory when running shell commands in YOLO/AUTO mode.
var sensitivePathPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(~|\$HOME|%USERPROFILE%|/root|/home/[^/\s]+)[/\\]\.ssh\b`),
	regexp.MustCompile(`(?i)(~|\$HOME|%USERPROFILE%|/root|/home/[^/\s]+)[/\\]\.cloudflared\b`),
	regexp.MustCompile(`(?i)(/etc/shadow|/etc/devbridge)\b`),
	regexp.MustCompile(`(?i)(%LOCALAPPDATA%|AppData[/\\]Local)[/\\]DevBridge\b`),
	regexp.MustCompile(`(?i)\b(\.ipc_token|tunnel\.dpapi|tunnel\.token)\b`),
}

type Jail struct {
	Root string
}

// New creates a Hard Project Jail bound strictly to canonicalRoot.
func New(projectRoot string) (*Jail, error) {
	if strings.TrimSpace(projectRoot) == "" {
		return nil, fmt.Errorf("%w: empty root", ErrSandboxViolation)
	}
	abs, err := filepath.Abs(projectRoot)
	if err != nil {
		return nil, err
	}
	canon, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(canon)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("%w: root is not a directory", ErrSandboxViolation)
	}
	return &Jail{Root: filepath.Clean(canon)}, nil
}

func isReservedWindowsName(name string) bool {
	base := strings.ToUpper(strings.TrimSuffix(name, filepath.Ext(name)))
	return reservedWinNames[base]
}

// Resolve validates that relPath stays strictly inside j.Root, rejecting "..", absolute paths,
// reserved Windows names, and any symlink component that resolves outside j.Root.
func (j *Jail) Resolve(relPath string) (string, error) {
	relPath = strings.TrimSpace(relPath)
	if relPath == "" || relPath == "." {
		return j.Root, nil
	}
	if strings.ContainsRune(relPath, 0) {
		return "", fmt.Errorf("%w: null byte in path", ErrSandboxViolation)
	}
	if filepath.IsAbs(relPath) || strings.HasPrefix(relPath, "/") || strings.HasPrefix(relPath, "\\") {
		return "", fmt.Errorf("%w: absolute path not allowed", ErrSandboxViolation)
	}
	// Reject Windows drive letter prefix like C:foo
	if len(relPath) >= 2 && relPath[1] == ':' {
		return "", fmt.Errorf("%w: drive path not allowed", ErrSandboxViolation)
	}
	norm := strings.ReplaceAll(relPath, "\\", "/")
	clean := filepath.Clean(filepath.FromSlash(norm))
	if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%w: path traversal blocked", ErrSandboxViolation)
	}
	parts := strings.Split(filepath.ToSlash(clean), "/")
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		if p == ".." {
			return "", fmt.Errorf("%w: path traversal blocked", ErrSandboxViolation)
		}
		if isReservedWindowsName(p) {
			return "", fmt.Errorf("%w: reserved device name %q blocked", ErrSandboxViolation, p)
		}
	}

	full := filepath.Join(j.Root, clean)
	if !j.isInside(full) {
		return "", fmt.Errorf("%w: outside root", ErrSandboxViolation)
	}

	// Walk every existing prefix component to catch symlink escapes even for not-yet-created files.
	cur := j.Root
	for _, p := range parts {
		if p == "" || p == "." {
			continue
		}
		cur = filepath.Join(cur, p)
		fi, err := os.Lstat(cur)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				break
			}
			return "", err
		}
		if fi.Mode()&os.ModeSymlink != 0 {
			target, err := filepath.EvalSymlinks(cur)
			if err != nil {
				return "", fmt.Errorf("%w: broken or escaping symlink", ErrSandboxViolation)
			}
			if !j.isInside(target) {
				return "", fmt.Errorf("%w: symlink escape blocked", ErrSandboxViolation)
			}
		}
	}

	// Final check if full path already exists
	if resolved, err := filepath.EvalSymlinks(full); err == nil {
		if !j.isInside(resolved) {
			return "", fmt.Errorf("%w: resolved path outside root", ErrSandboxViolation)
		}
	}
	return full, nil
}

func (j *Jail) isInside(candidate string) bool {
	rel, err := filepath.Rel(j.Root, filepath.Clean(candidate))
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

type FileEntry struct {
	Path  string `json:"path"`
	IsDir bool   `json:"is_dir"`
	Size  int64  `json:"size"`
}

func (j *Jail) ListFiles(subDir string, maxEntries int) ([]FileEntry, error) {
	if maxEntries <= 0 || maxEntries > 500 {
		maxEntries = 200
	}
	start, err := j.Resolve(subDir)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, 64)
	err = filepath.WalkDir(start, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if path == start {
			return nil
		}
		if d.IsDir() && ignoredDirs[d.Name()] {
			return filepath.SkipDir
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(j.Root, path)
		if err != nil {
			return nil
		}
		var sz int64
		if info, err := d.Info(); err == nil {
			sz = info.Size()
		}
		out = append(out, FileEntry{
			Path:  filepath.ToSlash(rel),
			IsDir: d.IsDir(),
			Size:  sz,
		})
		if len(out) >= maxEntries {
			return errStopWalk
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return nil, err
	}
	return out, nil
}

func (j *Jail) ReadFile(relPath string, startLine, endLine int) (string, int, error) {
	full, err := j.Resolve(relPath)
	if err != nil {
		return "", 0, err
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", 0, err
	}
	if info.IsDir() {
		return "", 0, errors.New("cannot read directory as file")
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return "", 0, err
	}
	if bytes.IndexByte(raw[:minInt(len(raw), 4096)], 0) >= 0 {
		return "", 0, errors.New("binary file cannot be read as text")
	}
	lines := strings.Split(string(raw), "\n")
	total := len(lines)
	if startLine <= 0 {
		startLine = 1
	}
	if endLine <= 0 || endLine > total {
		endLine = total
	}
	if startLine > endLine {
		return "", total, nil
	}
	slice := strings.Join(lines[startLine-1:endLine], "\n")
	if len(slice) > MaxReadBytes {
		slice = slice[:MaxReadBytes] + "\n...[truncated at 256KB]"
	}
	return slice, total, nil
}

func (j *Jail) WriteFile(relPath, content string) error {
	if len(content) > MaxWriteBytes {
		return fmt.Errorf("content exceeds %d byte limit", MaxWriteBytes)
	}
	full, err := j.Resolve(relPath)
	if err != nil {
		return err
	}
	dir := filepath.Dir(full)
	if !j.isInside(dir) {
		return fmt.Errorf("%w: parent outside root", ErrSandboxViolation)
	}
	if err := os.MkdirAll(dir, 0755); err != nil {
		return err
	}
	// Atomic write inside jailed directory
	tmp, err := os.CreateTemp(dir, ".devbridge-tmp-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := tmp.WriteString(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmpName, full)
}

func (j *Jail) PatchFile(relPath, oldStr, newStr string, replaceAll bool) (int, error) {
	if oldStr == "" {
		return 0, errors.New("old_text must not be empty")
	}
	full, err := j.Resolve(relPath)
	if err != nil {
		return 0, err
	}
	if st, statErr := os.Stat(full); statErr == nil && st.Size() > MaxWriteBytes {
		return 0, fmt.Errorf("file size %d exceeds %d byte patch limit", st.Size(), MaxWriteBytes)
	}
	raw, err := os.ReadFile(full)
	if err != nil {
		return 0, err
	}
	src := string(raw)
	count := strings.Count(src, oldStr)
	if count == 0 {
		return 0, errors.New("old_text not found in file")
	}
	var updated string
	if replaceAll {
		updated = strings.ReplaceAll(src, oldStr, newStr)
	} else {
		updated = strings.Replace(src, oldStr, newStr, 1)
		count = 1
	}
	if err := j.WriteFile(relPath, updated); err != nil {
		return 0, err
	}
	return count, nil
}

type SearchMatch struct {
	Path string `json:"path"`
	Line int    `json:"line"`
	Text string `json:"text"`
}

func (j *Jail) Search(query string, maxMatches int) ([]SearchMatch, error) {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil, errors.New("search query is empty")
	}
	if maxMatches <= 0 || maxMatches > 200 {
		maxMatches = 50
	}
	matches := make([]SearchMatch, 0, 16)
	err := filepath.WalkDir(j.Root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if d.IsDir() {
			if path != j.Root && ignoredDirs[d.Name()] {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil || info.Size() > MaxWriteBytes {
			return nil
		}
		f, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer f.Close()
		scanner := bufio.NewScanner(f)
		buf := make([]byte, 0, 64*1024)
		scanner.Buffer(buf, 512*1024)
		lineNum := 0
		rel, _ := filepath.Rel(j.Root, path)
		relSlash := filepath.ToSlash(rel)
		for scanner.Scan() {
			lineNum++
			line := scanner.Text()
			if strings.ContainsRune(line, 0) {
				break
			}
			if strings.Contains(line, query) {
				text := strings.TrimSpace(line)
				if len(text) > 200 {
					text = text[:200] + "..."
				}
				matches = append(matches, SearchMatch{
					Path: relSlash,
					Line: lineNum,
					Text: text,
				})
				if len(matches) >= maxMatches {
					return errStopWalk
				}
			}
		}
		return nil
	})
	if err != nil && !errors.Is(err, errStopWalk) {
		return nil, err
	}
	return matches, nil
}

// SanitizedEnv builds a clean process environment stripping DevBridge, Cloudflare & secret tokens.
