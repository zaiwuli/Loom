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
	ver := strings.TrimSpace(os.Getenv("LOOM_VERSION"))
	if ver == "" {
		ver = "v0.1.0"
	}
	return Config{
		ListenAddr: addr,
		DataDir:    dataDir,
		DBPath:     filepath.Join(dataDir, "loom.db"),
		OCRURL:     strings.TrimRight(strings.TrimSpace(os.Getenv("LOOM_OCR_URL")), "/"),
		Version:    ver,
	}
}
