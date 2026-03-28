package config

import (
	"fmt"
	"os"
	"path/filepath"
)

type Config struct {
	ListenAddr string
	DataDir    string
	StatePath  string
	APIKey     string
	BaseURL    string
}

func Load() (*Config, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, fmt.Errorf("resolve home dir: %w", err)
	}

	dataDir := getenv("ROUTERD_DATA_DIR", filepath.Join(home, ".9router-go"))
	listen := getenv("ROUTERD_LISTEN", "127.0.0.1:4317")
	apiKey := getenv("ROUTERD_API_KEY", "dev-9router-go")
	baseURL := getenv("ROUTERD_BASE_URL", "http://127.0.0.1:4317")

	return &Config{
		ListenAddr: listen,
		DataDir:    dataDir,
		StatePath:  filepath.Join(dataDir, "state.db"),
		APIKey:     apiKey,
		BaseURL:    baseURL,
	}, nil
}

func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
