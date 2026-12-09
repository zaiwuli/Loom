package plan

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf16"

	"github.com/zaiwuli/Loom/internal/archive"
)

const (
	CodecPrefix = "LOOM1:"
	codecSalt   = "LoomWeaveSalt#2026!NAS"
)

type TreeNode struct {
	FID       string `json:"fid,omitempty"`
	ParentCID string `json:"parent_cid,omitempty"`
	Path      string `json:"path"`
	IsDir     bool   `json:"is_dir,omitempty"`
	Size      int64  `json:"size,omitempty"`
}

type ResolvedYearOverride struct {
	CID     string `json:"cid,omitempty"`
	RelPath string `json:"rel_path"`          // "" means applies to the entire exported root_cid tree
	Scope   string `json:"scope,omitempty"`   // "root" | "subdir" | "keyword"
	Keyword string `json:"keyword,omitempty"` // legacy keyword rule when no CID
	Year    int    `json:"year"`
}

type DuplicateGroup struct {
	SHA1          string   `json:"sha1"`
	Size          int64    `json:"size,omitempty"`
	ExistsInLib   string   `json:"exists_in_lib,omitempty"` // matched file name in output archive library, if any
	Paths         []string `json:"paths"`                   // relative paths in this exported tree
	UnmappedNames []string `json:"unmapped_names,omitempty"`
}

type TreeExport struct {
	Version       int                    `json:"version"`
	RootCID       string                 `json:"root_cid,omitempty"`
	RootPath      string                 `json:"root_path,omitempty"`
	Source        string                 `json:"source"` // loom_115 | loom_115_cloud_export | external_txt
	RulesSnapshot *archive.RuleConfig    `json:"rules_snapshot,omitempty"`
	YearOverrides []ResolvedYearOverride `json:"year_overrides,omitempty"`
	EmptyDirs     []string               `json:"empty_dirs,omitempty"`
	Duplicates    []DuplicateGroup       `json:"duplicates,omitempty"`
	Nodes         []TreeNode             `json:"nodes"`
}

type PlanItem struct {
	FID          string `json:"fid,omitempty"`
	ParentCID    string `json:"parent_cid,omitempty"`
	IsDir        bool   `json:"is_dir,omitempty"`
	OriginalPath string `json:"original_path"`
	TargetDir    string `json:"target_dir"`
	TargetName   string `json:"target_name"`
	Action       string `json:"action"` // move | skip
	Reason       string `json:"reason,omitempty"`
}

type PlanDocument struct {
	Version   int                `json:"version"`
	RootCID   string             `json:"root_cid,omitempty"`
	Summary   string             `json:"summary,omitempty"`
	Items     []PlanItem         `json:"items"`
	RulePatch *archive.RulePatch `json:"rule_patch,omitempty"`
}

func xorBytes(data []byte) []byte {
	salt := []byte(codecSalt)
	out := make([]byte, len(data))
	for i, b := range data {
		out[i] = b ^ salt[i%len(salt)]
	}
	return out
}

// Encode serializes v into the LOOM1 obfuscated text format (JSON -> Zlib -> XOR -> Base64).
func Encode(v any) (string, error) {
	raw, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	var zbuf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&zbuf, zlib.BestCompression)
	if err != nil {
		return "", err
	}
	if _, err := zw.Write(raw); err != nil {
		_ = zw.Close()
		return "", err
	}
	if err := zw.Close(); err != nil {
		return "", err
	}
	obf := xorBytes(zbuf.Bytes())
	return CodecPrefix + base64.StdEncoding.EncodeToString(obf), nil
}

// Decode decodes either a LOOM1 encoded string or plain JSON into dst.
func Decode(text string, dst any) error {
	s := strings.TrimSpace(text)
	if s == "" {
		return errors.New("empty payload")
	}
	if strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[") {
		return json.Unmarshal([]byte(s), dst)
	}
	s = strings.TrimPrefix(s, CodecPrefix)
	obf, err := base64.StdEncoding.DecodeString(s)
	if err != nil {
		return fmt.Errorf("invalid base64: %w", err)
	}
	compressed := xorBytes(obf)
	zr, err := zlib.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return fmt.Errorf("invalid zlib payload: %w", err)
	}
	defer zr.Close()
	raw, err := io.ReadAll(io.LimitReader(zr, 32*1024*1024))
	if err != nil {
		return fmt.Errorf("decompress payload: %w", err)
	}
	return json.Unmarshal(raw, dst)
}

// SanitizeRelPath normalizes a relative target directory path and rejects path traversal.
func SanitizeRelPath(p string) (string, error) {
	s := strings.ReplaceAll(strings.TrimSpace(p), "\\", "/")
	if s == "" || s == "." || s == "/" {
		return "", nil
	}
	if strings.HasPrefix(s, "/") || strings.Contains(s, "\x00") {
		return "", fmt.Errorf("不允许绝对路径或非法字符: %q", p)
	}
	parts := strings.Split(s, "/")
	clean := make([]string, 0, len(parts))
	for _, seg := range parts {
		seg = strings.TrimSpace(seg)
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", fmt.Errorf("禁止路径穿越 (..): %q", p)
		}
		clean = append(clean, seg)
	}
	return strings.Join(clean, "/"), nil
}

// ValidateBasename ensures a target filename contains no path separators or traversal markers.
func ValidateBasename(name string) error {
	n := strings.TrimSpace(name)
	if n == "" || n == "." || n == ".." || strings.ContainsAny(n, `/\`) || strings.ContainsRune(n, '\x00') {
		return fmt.Errorf("非法文件名: %q", name)
	}
	return nil
}

// Parse115TextTree parses an exported 115 directory tree text file (including └── 4-space indents
// and plain slash-delimited path lists).
func Parse115TextTree(raw string) []TreeNode {
	raw = strings.TrimPrefix(raw, "\uFEFF")
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")

	type stackFrame struct {
		depth int
		name  string
	}
	var stack []stackFrame
	var nodes []TreeNode

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		// Plain slash path line (no tree-drawing chars) -> emit normalized path directly.
		if !strings.ContainsAny(line, "├└─|│") && strings.Contains(line, "/") {
			clean := strings.Trim(strings.ReplaceAll(strings.TrimSpace(line), "\\", "/"), "/")
			if clean != "" {
				nodes = append(nodes, TreeNode{Path: clean, IsDir: false})
			}
			continue
		}

		depth, name := parseTreeLine(line)
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}

		for len(stack) > 0 && stack[len(stack)-1].depth >= depth {
			stack = stack[:len(stack)-1]
		}
		parts := make([]string, 0, len(stack)+1)
		for _, f := range stack {
			parts = append(parts, f.name)
		}
		parts = append(parts, name)
		relPath := strings.Join(parts, "/")

		if len(nodes) > 0 && len(stack) > 0 {
			parentPath := strings.Join(parts[:len(parts)-1], "/")
			for i := len(nodes) - 1; i >= 0; i-- {
				if nodes[i].Path == parentPath {
					nodes[i].IsDir = true
					break
				}
			}
		}

		stack = append(stack, stackFrame{depth: depth, name: name})
		nodes = append(nodes, TreeNode{Path: relPath, IsDir: false})
	}
	return nodes
}

func parseTreeLine(line string) (int, string) {
	runes := []rune(line)
	depth := 0
	spaces := 0
	i := 0
	for i < len(runes) {
		r := runes[i]
		if r == ' ' {
			spaces++
			if spaces == 4 {
				depth++
				spaces = 0
			}
			i++
			continue
		}
		if r == '\t' {
			depth++
			spaces = 0
			i++
			continue
		}
		if r == '|' || r == '│' || r == '├' || r == '└' {
			if spaces > 0 {
				spaces = 0
			}
			depth++
			i++
			// Consume branch connector dashes and up to 3 trailing spaces in the same indent column.
			dashes := 0
			for i < len(runes) && (runes[i] == '─' || runes[i] == '—' || runes[i] == '–' || runes[i] == '-') {
				dashes++
				i++
			}
			if dashes > 0 {
				for i < len(runes) && runes[i] == ' ' {
					i++
				}
				break
			}
			colSpaces := 0
			for i < len(runes) && runes[i] == ' ' && colSpaces < 3 {
				colSpaces++
				i++
			}
			continue
		}
		break
	}
	return depth, strings.TrimSpace(string(runes[i:]))
}

// DecodeTextBytes decodes UTF-16LE, UTF-16BE (with BOM), or UTF-8 bytes into a Go string.
// 115 Web's exported directory tree .txt files are typically UTF-16LE with BOM (0xFF 0xFE).
func DecodeTextBytes(raw []byte) string {
	if len(raw) >= 2 && raw[0] == 0xFF && raw[1] == 0xFE {
		body := raw[2:]
		u16 := make([]uint16, len(body)/2)
		for i := range u16 {
			u16[i] = binary.LittleEndian.Uint16(body[i*2 : i*2+2])
		}
		return string(utf16.Decode(u16))
	}
	if len(raw) >= 2 && raw[0] == 0xFE && raw[1] == 0xFF {
		body := raw[2:]
		u16 := make([]uint16, len(body)/2)
		for i := range u16 {
			u16[i] = binary.BigEndian.Uint16(body[i*2 : i*2+2])
		}
		return string(utf16.Decode(u16))
	}
	if len(raw) >= 3 && raw[0] == 0xEF && raw[1] == 0xBB && raw[2] == 0xBF {
		return string(raw[3:])
	}
	return string(raw)
}

// StripSingleRoot removes the top-level wrapper folder(s) emitted by 115 Web's export_dir
// (e.g. "|——待整理" or "|——根目录" -> "|  |——123" wrapping all children) so every path is
// cleanly relative to the exported CID.
func StripSingleRoot(nodes []TreeNode) []TreeNode {
	stripOnce := func(in []TreeNode) ([]TreeNode, string, bool) {
		if len(in) <= 1 || !in[0].IsDir || strings.Contains(in[0].Path, "/") {
			return in, "", false
		}
		rootName := in[0].Path
		prefix := rootName + "/"
		for _, n := range in[1:] {
			if !strings.HasPrefix(n.Path, prefix) {
				return in, "", false
			}
		}
		out := make([]TreeNode, 0, len(in)-1)
		for _, n := range in[1:] {
			n.Path = strings.TrimPrefix(n.Path, prefix)
			out = append(out, n)
		}
		return out, rootName, true
	}
	out, stripped, ok := stripOnce(nodes)
	if ok && (stripped == "根目录" || stripped == "115 根目录") {
		out, _, _ = stripOnce(out)
	}
	return out
}
