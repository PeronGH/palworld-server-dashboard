package server

import (
	"bufio"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	Host                    string
	Port                    string
	DemoMode                bool
	PanelAuthFile           string
	PanelInitialAdminPass   string
	PanelInitialModPass     string
	PalworldRestURL         string
	PalworldAdminPassword   string
	PublicViewEnabled       bool
	PublicViewCacheSeconds  int
	PublicViewAnonymize     bool
	RateLimitTrustProxy     bool
	ChatLogFile             string
	DockerContainer         string
	SystemdUnit             string
	RestartRequestPath      string
	FpsSamplerEnabled       bool
	FpsHistoryFile          string
	FpsSampleSeconds        int
	FpsWindowMinutes        int
	FpsSaneMax              int
	PlayerActivityEnabled   bool
	PlayerActivityFile      string
}

func (c Config) ListenAddr() string {
	return c.Host + ":" + c.Port
}

func (c Config) RestartCancelPath() string {
	return filepath.Join(filepath.Dir(c.RestartRequestPath), "restart.cancel")
}

func (c Config) PublicViewCacheTTL() time.Duration {
	return time.Duration(c.PublicViewCacheSeconds) * time.Second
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
	host := envDefault("HOSTNAME", "0.0.0.0")
	port := envDefault("PORT", "3000")

	gamePass := os.Getenv("PALWORLD_ADMIN_PASSWORD")
	if gamePass == "" {
		gamePass = os.Getenv("PALWORLD_REAL_ADMIN_PASSWORD")
	}

	return Config{
		Host:                   host,
		Port:                   port,
		DemoMode:               os.Getenv("DEMO_MODE") == "1",
		PanelAuthFile:          envDefault("PANEL_AUTH_FILE", "./data/panel-auth.json"),
		PanelInitialAdminPass:  os.Getenv("PANEL_INITIAL_ADMIN_PASSWORD"),
		PanelInitialModPass:    os.Getenv("PANEL_INITIAL_MOD_PASSWORD"),
		PalworldRestURL:        strings.TrimRight(envDefault("PALWORLD_REST_URL", "http://127.0.0.1:8212"), "/"),
		PalworldAdminPassword:  gamePass,
		PublicViewEnabled:      envBool("PUBLIC_VIEW_ENABLED"),
		PublicViewCacheSeconds: envIntClamped("PUBLIC_VIEW_CACHE_SECONDS", 10, 5, 60),
		PublicViewAnonymize:    envBool("PUBLIC_VIEW_ANONYMIZE_NAMES"),
		RateLimitTrustProxy:    os.Getenv("RATE_LIMIT_TRUST_PROXY") == "true",
		ChatLogFile:            strings.TrimSpace(os.Getenv("PALWORLD_CHAT_LOG_FILE")),
		DockerContainer:        strings.TrimSpace(os.Getenv("PALWORLD_DOCKER_CONTAINER")),
		SystemdUnit:            envDefault("PALWORLD_SYSTEMD_UNIT", "palworld"),
		RestartRequestPath:     envDefault("PALWORLD_RESTART_REQUEST_PATH", "/run/palworld/restart.request"),
		FpsSamplerEnabled:      envBool("PALWORLD_FPS_SAMPLER"),
		FpsHistoryFile:         envDefault("PALWORLD_FPS_HISTORY_FILE", "./data/fps-history.json"),
		FpsSampleSeconds:       envIntClamped("FPS_SAMPLE_SECONDS", 5, 1, 60),
		FpsWindowMinutes:       envIntClamped("FPS_WINDOW_MINUTES", 60, 5, 1440),
		FpsSaneMax:             envIntClamped("FPS_SANE_MAX", 65, 1, 100000),
		PlayerActivityEnabled:  envBool("PALWORLD_PLAYER_ACTIVITY"),
		PlayerActivityFile:     envDefault("PALWORLD_PLAYER_ACTIVITY_FILE", "./data/player-activity.json"),
	}
}

func envDefault(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(key)))
	return v == "1" || v == "true"
}

func envIntClamped(key string, fallback, lo, hi int) int {
	raw := strings.TrimSpace(os.Getenv(key))
	if raw == "" {
		return fallback
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	if n < lo {
		return lo
	}
	if n > hi {
		return hi
	}
	return n
}
