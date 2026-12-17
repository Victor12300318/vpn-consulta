package config

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

type Config struct {
	APIKey         string
	BaseURL        string
	WSBase         string
	Port           int
	PollDefaultMs  int
	MockMode       bool
	AllowedOrigins []string
	WorkspacesFile string
	StaticDir      string
}

func DeriveWSBase(httpBase string) string {
	s := strings.TrimRight(httpBase, "/")
	if strings.HasPrefix(s, "https://") {
		return "wss://" + strings.TrimPrefix(s, "https://")
	}
	if strings.HasPrefix(s, "http://") {
		return "ws://" + strings.TrimPrefix(s, "http://")
	}
	return s
}

func Load() Config {
	baseURL := strings.TrimRight(envOr("ELEVENLABS_BASE_URL", "https://api.elevenlabs.io"), "/")
	wsBase := strings.TrimRight(envOr("ELEVENLABS_WS_BASE", DeriveWSBase(baseURL)), "/")

	port := envInt("BACKEND_PORT", 8787)
	pollMs := envInt("POLL_DEFAULT_MS", 4000)
	mockMode := strings.EqualFold(strings.TrimSpace(os.Getenv("MOCK_MODE")), "true")

	var origins []string
	for _, part := range strings.Split(os.Getenv("ALLOWED_ORIGINS"), ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			origins = append(origins, trimmed)
		}
	}

	wsFile := os.Getenv("WORKSPACES_FILE")
	if wsFile == "" {
		wsFile = filepath.Join("data", "workspaces.json")
	}

	staticDir := os.Getenv("STATIC_DIR")
	if staticDir == "" {
		if _, err := os.Stat("index.html"); err == nil {
			staticDir = "."
		} else if _, err := os.Stat(filepath.Join("..", "index.html")); err == nil {
			staticDir = ".."
		}
	}

	return Config{
		APIKey:         strings.TrimSpace(os.Getenv("ELEVENLABS_API_KEY")),
		BaseURL:        baseURL,
		WSBase:         wsBase,
		Port:           port,
		PollDefaultMs:  pollMs,
		MockMode:       mockMode,
		AllowedOrigins: origins,
		WorkspacesFile: wsFile,
		StaticDir:      staticDir,
	}
}

func envOr(key, fallback string) string {
	if v := strings.TrimSpace(os.Getenv(key)); v != "" {
		return v
	}
	return fallback
}

func envInt(key string, fallback int) int {
	v := strings.TrimSpace(os.Getenv(key))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil || n <= 0 {
		return fallback
	}
	return n
}
