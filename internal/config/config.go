package config

import (
	"os"
	"path/filepath"
	"strings"
)

type Config struct {
	ListenAddr string
	DataDir    string
	DBPath     string
	MediaRoot  string
	WorkDir    string
	OCRURL     string
	Version    string
}

func Load() Config {
	addr := strings.TrimSpace(os.Getenv("LOOM_LISTEN"))
	if addr == "" {
		addr = ":5656"
	}
	dataDir := strings.TrimSpace(os.Getenv("LOOM_DATA_DIR"))
	if dataDir == "" {
		dataDir = "/data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		dataDir = "./data"
		_ = os.MkdirAll(dataDir, 0o755)
	}
	mediaRoot := strings.TrimSpace(os.Getenv("LOOM_MEDIA_ROOT"))
	if mediaRoot == "" {
		mediaRoot = "/media"
	}
	workDir := strings.TrimSpace(os.Getenv("LOOM_WORK_DIR"))
	if workDir == "" {
		workDir = "/work"
	}
	ver := strings.TrimSpace(os.Getenv("LOOM_VERSION"))
	if ver == "" {
		ver = "v0.1.0"
	}
	return Config{
		ListenAddr: addr,
		DataDir:    dataDir,
		DBPath:     filepath.Join(dataDir, "loom.db"),
		MediaRoot:  filepath.Clean(mediaRoot),
		WorkDir:    filepath.Clean(workDir),
		OCRURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("LOOM_OCR_URL")), "/"),
		Version:    ver,
	}
}
