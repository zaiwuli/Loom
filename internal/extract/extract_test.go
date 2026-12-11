package extract

import (
	"archive/zip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func createTestZip(t *testing.T, zipPath string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = w.Write([]byte(content))
	}
	_ = zw.Close()
	_ = f.Close()
}

func TestBuiltinExtractSquashRootAndSecurityGuards(t *testing.T) {
	dir := t.TempDir()
	eng := NewEngine()

	// 1. Valid nested single-wrapper archive with SquashRoot=true.
	goodZip := filepath.Join(dir, "album.zip")
	createTestZip(t, goodZip, map[string]string{
		"album/album/photo1.jpg": "jpgdata1",
		"album/album/photo2.jpg": "jpgdata2",
	})
	res, err := eng.Extract(t.Context(), Options{
		Source:     goodZip,
		OutputDir:  filepath.Join(dir, "out", "album"),
		SquashRoot: true,
	})
	if err != nil {
		t.Fatalf("Extract failed: %v", err)
	}
	if len(res.Files) != 2 || res.Files[0].Path != "photo1.jpg" {
		t.Fatalf("expected squashed files, got %+v", res.Files)
	}

	// 2. Path traversal archive MUST be rejected and leave no output dir.
	evilZip := filepath.Join(dir, "evil.zip")
	createTestZip(t, evilZip, map[string]string{
		"../escape.txt": "pwn",
	})
	evilOut := filepath.Join(dir, "out", "evil")
	if _, err := eng.Extract(t.Context(), Options{Source: evilZip, OutputDir: evilOut}); err != ErrUnsafePath {
		t.Fatalf("expected ErrUnsafePath, got %v", err)
	}
	if _, err := os.Stat(evilOut); !os.IsNotExist(err) {
		t.Fatalf("evil output dir should not exist")
	}
}

func TestDictParserAndLongNameAndVolumes(t *testing.T) {
	if got := ParseMethodDictMB("LZMA2:26"); got != 64 {
		t.Fatalf("LZMA2:26 = %d, want 64", got)
	}
	if got := ParseMethodDictMB("LZMA2:128m BCJ"); got != 128 {
		t.Fatalf("LZMA2:128m = %d, want 128", got)
	}
	if got := ParseMethodDictMB("LZMA2:24"); got != 16 {
		t.Fatalf("LZMA2:24 = %d, want 16", got)
	}

	longName := strings.Repeat("中", 100) + ".mkv" // 304 bytes UTF-8
	mapped, changed := MapLongName(longName)
	if !changed || len(mapped) > maxFilenameUTF8Bytes || !strings.HasSuffix(mapped, ".mkv") {
		t.Fatalf("unexpected MapLongName: changed=%v len=%d val=%q", changed, len(mapped), mapped)
	}

	// Split volume completeness check.
	vdir := t.TempDir()
	p1 := filepath.Join(vdir, "movie.part1.rar")
	p3 := filepath.Join(vdir, "movie.part3.rar")
	_ = os.WriteFile(p1, []byte("a"), 0o644)
	_ = os.WriteFile(p3, []byte("c"), 0o644)

	st := InspectVolume(p1)
	if !st.IsPrimary || st.Complete {
		t.Fatalf("expected missing part2, got %+v", st)
	}
	_ = os.WriteFile(filepath.Join(vdir, "movie.part2.rar"), []byte("b"), 0o644)
	st2 := InspectVolume(p1)
	if !st2.IsPrimary || !st2.Complete || len(st2.Members) != 3 {
		t.Fatalf("expected complete 3-part volume, got %+v", st2)
	}
	if stPart2 := InspectVolume(filepath.Join(vdir, "movie.part2.rar")); stPart2.IsPrimary {
		t.Fatalf("part2 must not be primary")
	}
}

func TestSevenZipEncryptedHeaderlessRetriesPasswordBook(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell mock requires unix")
	}
	dir := t.TempDir()
	fake7z := filepath.Join(dir, "fake7zz")
	script := `#!/bin/sh
mode="$1"
pwd=""
out=""
for arg in "$@"; do
  case "$arg" in
    -p*) pwd="${arg#-p}" ;;
    -o*) out="${arg#-o}" ;;
  esac
done
if [ -z "$pwd" ]; then
  IFS= read -r pwd || true
fi
if [ "$mode" = "l" ]; then
  printf "Path = secret.txt\nSize = 5\nEncrypted = +\n\n"
  exit 0
fi
if [ "$mode" = "x" ]; then
  if [ "$pwd" = "rightpass" ]; then
    printf "hello" > "$out/secret.txt"
    exit 0
  fi
  printf "corrupt" > "$out/partial.tmp"
  exit 2
fi
exit 1
`
	if err := os.WriteFile(fake7z, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	archivePath := filepath.Join(dir, "locked.zip")
	if err := os.WriteFile(archivePath, []byte("dummy"), 0o644); err != nil {
		t.Fatal(err)
	}
	staging := filepath.Join(dir, "staging")
	if err := os.MkdirAll(staging, 0o755); err != nil {
		t.Fatal(err)
	}

	usedPwd, err := runSevenZipSingleShot(t.Context(), Options{
		Binary:    fake7z,
		Source:    archivePath,
		Passwords: []string{"wrong1", "rightpass", "wrong2"},
		MaxBytes:  1024 * 1024,
		MaxFiles:  10,
	}, staging)
	if err != nil {
		t.Fatalf("runSevenZipSingleShot failed: %v", err)
	}
	if usedPwd != "rightpass" {
		t.Fatalf("usedPwd = %q, want rightpass", usedPwd)
	}
	if _, err := os.Stat(filepath.Join(staging, "partial.tmp")); !os.IsNotExist(err) {
		t.Fatalf("expected failed attempt artifact partial.tmp to be cleaned")
	}
	data, err := os.ReadFile(filepath.Join(staging, "secret.txt"))
	if err != nil || string(data) != "hello" {
		t.Fatalf("expected secret.txt=hello, got %q err=%v", string(data), err)
	}
}
