// Package config reads the scraper's settings from the environment.
//
// The variable names are the Node scraper's (PGHOST, NATSURL, SCRAPE_RUN,
// PUPPETEER_EXECUTABLE_PATH, ...), so the same ConfigMap and CronJobs run
// either implementation unchanged.
package config

import (
	"github.com/jinzhu/configor"
)

type Config struct {
	AppConfig      AppConfig
	DBConfig       DBConfig
	ProgressConfig ProgressConfig
	BrowserConfig  BrowserConfig
	FetchConfig    FetchConfig
}

type AppConfig struct {
	APPName string `default:"anime-scraper"`
	Version string `default:"x.x.x" env:"VERSION"`
	Env     string `default:"local" env:"ENV"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `default:"debug" env:"LOG_LEVEL"`
	// ScrapeRecordFile is where successfully scraped URLs are appended, so a
	// crawl that dies part way resumes where it stopped.
	ScrapeRecordFile string `default:"scrape_record.txt" env:"SCRAPE_RECORD_FILE"`
}

type DBConfig struct {
	Host     string `default:"localhost" env:"PGHOST"`
	Port     uint   `default:"5432" env:"PGPORT"`
	User     string `default:"postgres" env:"PGUSERNAME"`
	Password string `default:"mysecretpassword" env:"PGPASSWORD"`
	DataBase string `default:"anime" env:"PGDATABASE"`
	SSLMode  string `default:"disable" env:"PGSSLMODE"`
	// MigrationsTable is golang-migrate's bookkeeping table. Its own name, so
	// it never collides with TypeORM's `migrations` table in the same schema.
	MigrationsTable string `default:"anime_scraper_go_migrations" env:"PGMIGRATIONSTABLE"`
}

// ProgressConfig is the per-item progress feed scraper-api folds for the admin
// panel. Either value missing turns it off and the scrape runs as before.
type ProgressConfig struct {
	NatsURL string `env:"NATSURL"`
	Run     string `env:"SCRAPE_RUN"`
	// SubjectPrefix: events go to <prefix>.<run>.items.
	SubjectPrefix string `default:"scrape.runs" env:"SCRAPE_SUBJECT_PREFIX"`
}

type BrowserConfig struct {
	// ExecutablePath is the Chromium binary. Empty lets rod find or download one.
	ExecutablePath string `env:"PUPPETEER_EXECUTABLE_PATH"`
}

type FetchConfig struct {
	// Mode is how pages are loaded: auto (each page the cheapest way that
	// reads it: a plain GET for a source's server-rendered pages, headless
	// Chromium, started only if a page needs it, for the rest), browser
	// (Chromium for every page; server-rendered ones still load only their
	// HTML) or http (a plain GET for every page).
	Mode string `default:"auto" env:"FETCH_MODE"`
	// UserAgent for plain GETs (http mode, and auto's server-rendered
	// pages). The browser sends Chromium's own.
	UserAgent string `default:"weeb-vip-anime-scraper/1.0 (+https://weeb.vip)" env:"FETCH_USER_AGENT"`
	// RequestsPerSecond caps page loads per host across all workers; 0 means
	// no cap. One a second is about what the Node scraper managed with one
	// browser context, and MAL tolerated that.
	RequestsPerSecond float64 `default:"1" env:"FETCH_RPS"`
	// WaitOutBlocks keeps a run going through a block (MAL's heavy-access
	// page, its WAF challenge, error statuses) however long it lasts: every
	// worker pauses, doubling from 35s up to MaxPauseMinutes, and resumes
	// when pages load again. Off, six refusals in a row stop the run.
	WaitOutBlocks bool `env:"FETCH_WAIT_OUT_BLOCKS"`
	// MaxPauseMinutes caps one pause after a refusal.
	MaxPauseMinutes int `default:"30" env:"FETCH_MAX_PAUSE_MINUTES"`
}

func LoadConfig() (*Config, error) {
	var cfg Config
	if err := configor.Load(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

func LoadConfigOrPanic() Config {
	cfg, err := LoadConfig()
	if err != nil {
		panic(err)
	}
	return *cfg
}
