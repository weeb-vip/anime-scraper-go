//go:build integration

// Package dbtest runs the repositories and services against a real Postgres
// started in Docker, with the schema built by db.MigrateUpWith.
//
//	GOWORK=off go test -tags integration ./internal/db/dbtest/
//
// Set ANIME_SCRAPER_TEST_PGPORT to use an already running Postgres
// (postgres/pw on localhost) instead of starting one.
package dbtest

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/weeb-vip/anime-scraper-go/config"
	migrations "github.com/weeb-vip/anime-scraper-go/db"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
)

var (
	cfg      config.DBConfig
	database *db.DB
)

func TestMain(m *testing.M) {
	os.Exit(run(m))
}

func run(m *testing.M) int {
	port := os.Getenv("ANIME_SCRAPER_TEST_PGPORT")
	if port == "" {
		name := fmt.Sprintf("anime-scraper-go-test-%d", time.Now().UnixNano())
		out, err := exec.Command("docker", "run", "--rm", "-d", "--name", name,
			"-p", "127.0.0.1::5432", "-e", "POSTGRES_PASSWORD=pw", "-e", "POSTGRES_DB=anime",
			"postgres:16").CombinedOutput()
		if err != nil {
			fmt.Fprintf(os.Stderr, "starting postgres: %v\n%s", err, out)
			return 1
		}
		defer exec.Command("docker", "rm", "-f", name).Run()
		out, err = exec.Command("docker", "port", name, "5432/tcp").Output()
		if err != nil {
			fmt.Fprintf(os.Stderr, "docker port: %v\n", err)
			return 1
		}
		first := strings.Split(strings.TrimSpace(string(out)), "\n")[0]
		port = first[strings.LastIndex(first, ":")+1:]
	}
	p, _ := strconv.Atoi(port)
	cfg = config.DBConfig{
		Host: "127.0.0.1", Port: uint(p), User: "postgres", Password: "pw",
		DataBase: "anime", SSLMode: "disable", MigrationsTable: "anime_scraper_go_migrations",
	}

	var err error
	deadline := time.Now().Add(60 * time.Second)
	for {
		database, err = db.NewDatabase(cfg)
		if err == nil {
			err = database.DB.Exec("SELECT 1").Error
		}
		if err == nil {
			break
		}
		if time.Now().After(deadline) {
			fmt.Fprintf(os.Stderr, "postgres never came up: %v\n", err)
			return 1
		}
		time.Sleep(500 * time.Millisecond)
	}
	defer database.Close()

	// scraper-api owns thetvdb_link; create its shape so the season_number
	// trigger has something to attach to.
	if err := database.DB.Exec(`CREATE TABLE thetvdb_link (
		id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
		anime_id varchar NOT NULL,
		season_number integer,
		created_at timestamp DEFAULT now(),
		updated_at timestamp DEFAULT now())`).Error; err != nil {
		fmt.Fprintf(os.Stderr, "thetvdb_link: %v\n", err)
		return 1
	}
	if err := migrations.MigrateUpWith(cfg); err != nil {
		fmt.Fprintf(os.Stderr, "migrate up: %v\n", err)
		return 1
	}
	return m.Run()
}

func ctx() context.Context { return context.Background() }

func ptr[T any](v T) *T { return &v }

// reset empties every table the scraper writes.
func reset(t *testing.T) {
	t.Helper()
	err := database.DB.Exec(`TRUNCATE anime, anime_seasons, myanimelist_link, anime_character,
		anime_episodes, anime_staff, anime_character_staff_link, anime_character_anime_link,
		work, work_character_link, thetvdb_link RESTART IDENTITY CASCADE`).Error
	if err != nil {
		t.Fatal(err)
	}
}

func rawString(t *testing.T, sql string, args ...any) *string {
	t.Helper()
	var out *string
	if err := database.DB.Raw(sql, args...).Row().Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

func rawInt(t *testing.T, sql string, args ...any) int64 {
	t.Helper()
	var out int64
	if err := database.DB.Raw(sql, args...).Row().Scan(&out); err != nil {
		t.Fatal(err)
	}
	return out
}

// tick lets CURRENT_TIMESTAMP move between statements.
func tick() { time.Sleep(15 * time.Millisecond) }
