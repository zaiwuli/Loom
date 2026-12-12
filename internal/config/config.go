package config

import (
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	ListenAddr      string
	DataDir         string
	DBPath          string
	MediaRoot       string
	WorkDir         string
	Version         string
	P115HourlyLimit int
	P115DailyLimit  int
}

func firstEnv(keys ...string) string {
	for _, k := range keys {
		if v := strings.TrimSpace(os.Getenv(k)); v != "" {
			return v
		}
	}
	return ""
}

func firstEnvInt(fallback int, keys ...string) int {
	if raw := firstEnv(keys...); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			return n
		}
	}
	return fallback
}

func Load() Config {
	addr := firstEnv("LOOM_LISTEN", "ZHIJI_LISTEN")
	if addr == "" {
		addr = ":5656"
	}
	dataDir := firstEnv("LOOM_DATA_DIR", "ZHIJI_DATA_DIR")
	if dataDir == "" {
		dataDir = "/data"
	}
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		log.Fatalf("fatal: cannot create data directory %q (refusing to fall back to ephemeral container layer): %v", dataDir, err)
	}
	probe, err := os.CreateTemp(dataDir, ".loom-write-probe-*")
	if err != nil {
		log.Fatalf("fatal: data directory %q is not writable: %v", dataDir, err)
	}
	probeName := probe.Name()
	_ = probe.Close()
	_ = os.Remove(probeName)
	mediaRoot := firstEnv("LOOM_MEDIA_ROOT", "ZHIJI_MEDIA_ROOT")
	if mediaRoot == "" {
		mediaRoot = "/loom"
	}
	workDir := firstEnv("LOOM_WORK_DIR", "ZHIJI_WORK_DIR")
	if workDir == "" {
		workDir = "/loom/.loom-work"
	}
	ver := firstEnv("LOOM_VERSION", "ZHIJI_VERSION")
	if ver == "" {
		ver = "v2.0.0"
	}
	return Config{
		ListenAddr:      addr,
		DataDir:         dataDir,
		DBPath:          filepath.Join(dataDir, "loom.db"),
		MediaRoot:       filepath.Clean(mediaRoot),
		WorkDir:         filepath.Clean(workDir),
		Version:         ver,
		P115HourlyLimit: firstEnvInt(400, "LOOM_P115_HOURLY_LIMIT"),
		P115DailyLimit:  firstEnvInt(2800, "LOOM_P115_DAILY_LIMIT"),
	}
}
