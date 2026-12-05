package plan

import (
	"strings"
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
