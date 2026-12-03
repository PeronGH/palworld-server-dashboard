package server

import (
	"bufio"
	"os"
	"strings"
)

type Config struct {
	Host                  string
	Port                  string
	PanelAuthFile         string
	PanelInitialAdminPass string
	PalworldRestURL       string
	PalworldAdminPassword string
	RateLimitTrustProxy   bool
	FpsHistoryFile        string
	FpsSampleSeconds      int
	FpsWindowMinutes      int
	FpsSaneMax            int
	PlayerActivityFile    string
}

func (c Config) ListenAddr() string {
	return c.Host + ":" + c.Port
}

// LoadDotEnv loads KEY=VALUE pairs from a .env file without overriding variables
// already present in the process environment. Missing files are ignored.
func LoadDotEnv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		line = strings.TrimPrefix(line, "export ")
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		if _, exists := os.LookupEnv(key); exists {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 {
			if (val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'') {
				val = val[1 : len(val)-1]
			}
		}
		_ = os.Setenv(key, val)
	}
}

func LoadConfig() Config {
	return Config{
		Host:                  envDefault("HOSTNAME", "0.0.0.0"),
		Port:                  envDefault("PORT", "3000"),
		PanelAuthFile:         "./data/panel-auth.json",
		PanelInitialAdminPass: os.Getenv("PANEL_INITIAL_ADMIN_PASSWORD"),
		PalworldRestURL:       strings.TrimRight(envDefault("PALWORLD_REST_URL", "http://127.0.0.1:8212"), "/"),
		PalworldAdminPassword: os.Getenv("PALWORLD_ADMIN_PASSWORD"),
		RateLimitTrustProxy:   os.Getenv("RATE_LIMIT_TRUST_PROXY") == "true",
		FpsHistoryFile:        "./data/fps-history.json",
		FpsSampleSeconds:      5,
		FpsWindowMinutes:      60,
		FpsSaneMax:            65,
		PlayerActivityFile:    "./data/player-activity.json",
	}
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
