package main

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds runtime options. All values can be set through environment
// variables so the same binary works in Docker Compose and in HA add-ons.
type Config struct {
	Version           string
	ListenAddr        string
	AppDataDir        string
	XunleiURL         string
	XunleiKey         string
	AdminPort         int
	AdminURL          string
	DefaultDir        string
	XunleiHTTPTimeout time.Duration

	// XunleiFlavor is "xunlei-api" (default; talks to the xunlei-api sidecar)
	// or "ugreen" (talks directly to the Xunlei app inside UGOS Pro).
	XunleiFlavor      string
	UgreenBaseURL     string
	UgreenRawURL      string
	UgreenRawKey      string
	UgreenPanAuth     string
	UgreenDeviceSpace string

	MinSpeedKBps      int
	SpeedGrace        time.Duration
	SlowWindow        time.Duration
	TrialTimeout      time.Duration
	PollInterval      time.Duration
	PreflightTimeout  time.Duration
	MaxAttempts       int
	XunleiMaxActive   int
	MaxSearchResults  int
	SearchCacheTTL    time.Duration
	SourceTimeout     time.Duration
	SourceUserAgent   string
	DownloadPollPause time.Duration

	FollowMaxCandidates int

	HeimaBaseURL        string
	HeimaSearchPath     string
	HeimaCookie         string
	BitsearchBaseURL    string
	BitsearchSearchPath string
	BitsearchCookie     string
	NyaaBaseURL         string
	NyaaSearchPath      string
	NyaaCookie          string
}

func envDefault(key, def string) string {
	if v, ok := os.LookupEnv(key); ok && strings.TrimSpace(v) != "" {
		return strings.TrimSpace(v)
	}
	return def
}

func envInt(key string, def, min, max int) (int, error) {
	v := envDefault(key, strconv.Itoa(def))
	n, err := strconv.Atoi(v)
	if err != nil || n < min || n > max {
		return 0, fmt.Errorf("%s must be an integer between %d and %d", key, min, max)
	}
	return n, nil
}

func envSeconds(key string, def, min, max int) (time.Duration, error) {
	n, err := envInt(key, def, min, max)
	if err != nil {
		return 0, err
	}
	return time.Duration(n) * time.Second, nil
}

// LoadConfig reads configuration from the environment.
func LoadConfig() (Config, error) {
	var cfg Config
	var err error
	cfg.Version = envDefault("APP_VERSION", "0.2.0")
	cfg.ListenAddr = envDefault("LISTEN_ADDR", ":8080")
	cfg.AppDataDir = envDefault("APP_DATA_DIR", "/data/app")
	cfg.XunleiURL = envDefault("XUNLEI_API_URL", "http://127.0.0.1:18080")
	cfg.XunleiKey = envDefault("XUNLEI_API_KEY", "")
	cfg.AdminPort, err = envInt("XUNLEI_ADMIN_PORT", 2345, 1, 65535)
	if err != nil {
		return cfg, err
	}
	cfg.AdminURL = envDefault("XUNLEI_ADMIN_URL", "")
	cfg.DefaultDir = envDefault("XUNLEI_DEFAULT_DIR", "")
	cfg.UgreenBaseURL = strings.TrimRight(envDefault("UGREEN_BASE_URL", ""), "/")
	cfg.UgreenRawURL = envDefault("UGREEN_RAW_URL", "")
	cfg.UgreenRawKey = envDefault("UGREEN_RAW_KEY", "")
	cfg.UgreenPanAuth = envDefault("UGREEN_PAN_AUTH", "")
	cfg.UgreenDeviceSpace = envDefault("UGREEN_DEVICE_SPACE", "DEVICESPACE:1000")
	cfg.XunleiFlavor = strings.ToLower(envDefault("XUNLEI_FLAVOR", ""))
	if cfg.XunleiFlavor == "" {
		if cfg.UgreenBaseURL != "" {
			cfg.XunleiFlavor = "ugreen"
		} else {
			cfg.XunleiFlavor = "xunlei-api"
		}
	}
	if cfg.XunleiFlavor != "ugreen" && cfg.XunleiFlavor != "xunlei-api" {
		return cfg, fmt.Errorf("XUNLEI_FLAVOR must be xunlei-api or ugreen")
	}
	cfg.XunleiHTTPTimeout, err = envSeconds("XUNLEI_API_TIMEOUT_SECONDS", 50, 5, 180)
	if err != nil {
		return cfg, err
	}
	cfg.MinSpeedKBps, err = envInt("MIN_SPEED_KBPS", 100, 10, 100000)
	if err != nil {
		return cfg, err
	}
	cfg.SpeedGrace, err = envSeconds("SPEED_GRACE_SECONDS", 50, 5, 600)
	if err != nil {
		return cfg, err
	}
	cfg.SlowWindow, err = envSeconds("SLOW_WINDOW_SECONDS", 10, 3, 600)
	if err != nil {
		return cfg, err
	}
	cfg.TrialTimeout, err = envSeconds("TRIAL_TIMEOUT_SECONDS", 150, 20, 1800)
	if err != nil {
		return cfg, err
	}
	cfg.PollInterval, err = envSeconds("POLL_INTERVAL_SECONDS", 3, 1, 30)
	if err != nil {
		return cfg, err
	}
	cfg.PreflightTimeout, err = envSeconds("PREFLIGHT_TIMEOUT_SECONDS", 25, 5, 120)
	if err != nil {
		return cfg, err
	}
	cfg.MaxAttempts, err = envInt("MAX_ATTEMPTS", 5, 1, 10)
	if err != nil {
		return cfg, err
	}
	cfg.XunleiMaxActive, err = envInt("XUNLEI_MAX_ACTIVE_TASKS", 5, 1, 100)
	if err != nil {
		return cfg, err
	}
	cfg.MaxSearchResults, err = envInt("MAX_SEARCH_RESULTS", 12, 3, 40)
	if err != nil {
		return cfg, err
	}
	cacheMinutes, err := envInt("SEARCH_CACHE_TTL_MINUTES", 30, 1, 1440)
	if err != nil {
		return cfg, err
	}
	cfg.SearchCacheTTL = time.Duration(cacheMinutes) * time.Minute
	cfg.SourceTimeout, err = envSeconds("SOURCE_TIMEOUT_SECONDS", 12, 3, 60)
	if err != nil {
		return cfg, err
	}
	cfg.DownloadPollPause, err = envSeconds("DOWNLOAD_POLL_SECONDS", 2, 1, 30)
	if err != nil {
		return cfg, err
	}
	cfg.FollowMaxCandidates, err = envInt("FOLLOW_MAX_CANDIDATES", 80, 10, 200)
	if err != nil {
		return cfg, err
	}
	cfg.SourceUserAgent = envDefault("SOURCE_USER_AGENT", "")
	cfg.HeimaBaseURL = envDefault("HEIMA_BASE_URL", "https://heimaoo.top")
	cfg.HeimaSearchPath = envDefault("HEIMA_SEARCH_PATH", "/search?keyword={query}")
	cfg.HeimaCookie = envDefault("HEIMA_COOKIE", "")
	cfg.BitsearchBaseURL = envDefault("BITSEARCH_BASE_URL", "https://bitsearch.eu")
	cfg.BitsearchSearchPath = envDefault("BITSEARCH_SEARCH_PATH", "/search?q={query}")
	cfg.BitsearchCookie = envDefault("BITSEARCH_COOKIE", "")
	cfg.NyaaBaseURL = envDefault("NYAA_BASE_URL", "https://nyaa.si")
	cfg.NyaaSearchPath = envDefault("NYAA_SEARCH_PATH", "/?q={query}")
	cfg.NyaaCookie = envDefault("NYAA_COOKIE", "")
	return cfg, nil
}
