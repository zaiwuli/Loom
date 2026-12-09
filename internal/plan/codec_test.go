package plan

import (
	"encoding/binary"
	"strings"
	"unicode/utf16"
	"testing"
)

func TestEncodeDecodeRoundTrip(t *testing.T) {
	in := TreeExport{
		Version: 1,
		RootCID: "123456",
		Source:  "loom_115",
		Nodes: []TreeNode{
			{FID: "1001", Path: "电影/示例 (2025).mkv", Size: 1024},
			{FID: "1002", Path: "写真/合集", IsDir: true},
		},
	}
	enc, err := Encode(in)
	if err != nil {
		t.Fatalf("Encode failed: %v", err)
	}
	if !strings.HasPrefix(enc, CodecPrefix) {
		t.Fatalf("expected LOOM1 prefix, got %q", enc[:10])
	}
	if strings.Contains(enc, "示例") || strings.Contains(enc, "电影") {
		t.Fatalf("encoded payload leaked plaintext: %s", enc)
	}

	var out TreeExport
	if err := Decode(enc, &out); err != nil {
		t.Fatalf("Decode failed: %v", err)
	}
	if out.RootCID != in.RootCID || len(out.Nodes) != 2 || out.Nodes[0].Path != in.Nodes[0].Path {
		t.Fatalf("roundtrip mismatch: %+v", out)
	}
}

func TestParse115TextTreeNestedAndTrailingBranch(t *testing.T) {
	raw := `├── 2025下载
│   ├── 电影A.mkv
│   └── 电影A.srt
└── 写真套包
    ├── 001.jpg
    └── 子目录
        └── 花絮.mp4`
	nodes := Parse115TextTree(raw)
	if len(nodes) != 7 {
		t.Fatalf("expected 7 nodes, got %d: %+v", len(nodes), nodes)
	}
	if nodes[4].Path != "写真套包/001.jpg" || nodes[6].Path != "写真套包/子目录/花絮.mp4" {
		t.Fatalf("trailing branch indent failed: %+v", nodes)
	}
}

func TestParse115TextTreePlainSlashPaths(t *testing.T) {
	raw := "Movies/2026/A.mp4\nMovies/2026/B.mkv"
	nodes := Parse115TextTree(raw)
	if len(nodes) != 2 || nodes[0].Path != "Movies/2026/A.mp4" || nodes[1].Path != "Movies/2026/B.mkv" {
		t.Fatalf("unexpected plain slash nodes: %+v", nodes)
	}
}

func TestSanitizeRelPathAndValidateBasename(t *testing.T) {
	if _, err := SanitizeRelPath("../secret"); err == nil {
		t.Fatalf("expected error for .. traversal")
	}
	if _, err := SanitizeRelPath("/etc/passwd"); err == nil {
		t.Fatalf("expected error for absolute path")
	}
	if err := ValidateBasename("bad/name.mp4"); err == nil {
		t.Fatalf("expected error for slash in basename")
	}
	got, err := SanitizeRelPath(`电影\2025/4K/`)
	if err != nil || got != "电影/2025/4K" {
		t.Fatalf("unexpected normalized path: %q, err=%v", got, err)
	}
}

func TestParse115WebExportDirAndStripSingleRoot(t *testing.T) {
	raw := "|——待整理\r\n|  |——电影A.mkv\r\n|  |——子目录\r\n|  |  |——深层目录\r\n|  |  |  |——花絮.mp4"
	nodes := StripSingleRoot(Parse115TextTree(raw))
	if len(nodes) != 4 {
		t.Fatalf("expected 4 nodes after stripping root, got %d: %+v", len(nodes), nodes)
	}
	if nodes[0].Path != "电影A.mkv" || nodes[1].Path != "子目录" || !nodes[1].IsDir || nodes[3].Path != "子目录/深层目录/花絮.mp4" {
		t.Fatalf("unexpected 115 web tree parse result: %+v", nodes)
	}

	// Subfolder export wrapped in synthetic "根目录" -> "123" -> children should strip both wrappers.
	nestedRaw := "|——根目录\r\n|  |——123\r\n|  |  |——离线下载\r\n|  |  |  |——demo.mp4\r\n|  |  |——解压输出\r\n|  |  |  |——clip.mp4"
	nested := StripSingleRoot(Parse115TextTree(nestedRaw))
	if len(nested) != 4 || nested[0].Path != "离线下载" || nested[1].Path != "离线下载/demo.mp4" || nested[2].Path != "解压输出" {
		t.Fatalf("expected double wrapper 根目录/123 to be stripped, got: %+v", nested)
	}

	// Root export ("根目录" -> multiple top folders) must only strip "根目录" once.
	rootRaw := "|——根目录\r\n|  |——目录A\r\n|  |  |——a.mp4\r\n|  |——目录B\r\n|  |  |——b.mp4"
	rootNodes := StripSingleRoot(Parse115TextTree(rootRaw))
	if len(rootNodes) != 4 || rootNodes[0].Path != "目录A" || rootNodes[2].Path != "目录B" {
		t.Fatalf("expected root export to keep top folders, got: %+v", rootNodes)
	}
}

func TestDecodeTextBytesUTF16LE(t *testing.T) {
	sample := "|——根目录\r\n|  |——测试.mkv"
	u16 := utf16.Encode([]rune(sample))
	buf := make([]byte, 2+len(u16)*2)
	buf[0], buf[1] = 0xFF, 0xFE
	for i, v := range u16 {
		binary.LittleEndian.PutUint16(buf[2+i*2:2+i*2+2], v)
	}
	if got := DecodeTextBytes(buf); got != sample {
		t.Fatalf("UTF-16LE decode mismatch: got %q, want %q", got, sample)
	}
}
