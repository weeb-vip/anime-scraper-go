// Package db holds the scraper's schema as golang-migrate migrations,
// embedded in the binary.
//
// They reproduce what the Node scraper's TypeORM migrations built, written to
// be idempotent (IF NOT EXISTS throughout, guarded DO blocks), so running
// them against the production database TypeORM already migrated changes
// nothing; they only record themselves in config.DBConfig.MigrationsTable.
// The TypeORM migrations' one-off data backfills are not repeated.
package db

import (
	"embed"
	"errors"
	"fmt"
	"log"

	"github.com/golang-migrate/migrate/v4"
	"github.com/golang-migrate/migrate/v4/database/postgres"
	"github.com/golang-migrate/migrate/v4/source/iofs"
	"github.com/weeb-vip/anime-scraper-go/config"
	"github.com/weeb-vip/anime-scraper-go/internal/db"
)

//go:embed migrations/*.sql
var migrations embed.FS

func getMigration(cfg config.DBConfig) (*migrate.Migrate, error) {
	database, err := db.NewDatabase(cfg)
	if err != nil {
		return nil, err
	}
	sqldb, err := database.DB.DB()
	if err != nil {
		return nil, err
	}
	dbdriver, err := postgres.WithInstance(sqldb, &postgres.Config{MigrationsTable: cfg.MigrationsTable})
	if err != nil {
		return nil, fmt.Errorf("migration driver: %w", err)
	}
	src, err := iofs.New(migrations, "migrations")
	if err != nil {
		return nil, err
	}
	return migrate.NewWithInstance("iofs", src, cfg.DataBase, dbdriver)
}

// MigrateUp applies every pending migration, with the config from the
// environment.
func MigrateUp() error {
	return MigrateUpWith(config.LoadConfigOrPanic().DBConfig)
}

// MigrateDown rolls every migration back, with the config from the
// environment.
func MigrateDown() error {
	return MigrateDownWith(config.LoadConfigOrPanic().DBConfig)
}

func MigrateUpWith(cfg config.DBConfig) error {
	log.Println("Migrating up")
	m, err := getMigration(cfg)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.Up(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}

func MigrateDownWith(cfg config.DBConfig) error {
	m, err := getMigration(cfg)
	if err != nil {
		return err
	}
	defer m.Close()
	if err := m.Down(); err != nil && !errors.Is(err, migrate.ErrNoChange) {
		return err
	}
	return nil
}
