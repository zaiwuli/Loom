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

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func Load() Config {
	addr := firstEnv("ZHIJI_LISTEN", "LOOM_LISTEN")
	if addr == "" {
		addr = ":5656"
	}
	dataDir := firstEnv("ZHIJI_DATA_DIR", "LOOM_DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		dataDir = "./data"
		_ = os.MkdirAll(dataDir, 0o755)
	}
	mediaRoot := firstEnv("ZHIJI_MEDIA_ROOT", "LOOM_MEDIA_ROOT")
	if mediaRoot == "" {
		mediaRoot = "/media"
	}
	workDir := firstEnv("ZHIJI_WORK_DIR", "LOOM_WORK_DIR")
	if workDir == "" {
		workDir = "/work"
	}
	ver := firstEnv("ZHIJI_VERSION", "LOOM_VERSION")
	if ver == "" {
		ver = "v0.1.0"
	}
	return Config{
		ListenAddr: addr,
		DataDir:    dataDir,
		DBPath:     filepath.Join(dataDir, "loom.db"),
		MediaRoot:  filepath.Clean(mediaRoot),
		WorkDir:    filepath.Clean(workDir),
		OCRURL:     strings.TrimRight(firstEnv("ZHIJI_OCR_URL", "LOOM_OCR_URL"), "/"),
		Version:    ver,
	}
}
