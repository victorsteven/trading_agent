// Package migrations changes the schema of the PostgreSQL database with the
// SQL files of the migrations folder. It uses goose, which records the files
// it has applied in the table goose_db_version.
package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	_ "github.com/jackc/pgx/v5/stdlib" // PostgreSQL driver for database/sql
	"github.com/pressly/goose/v3"
)

const (
	// UpCommand applies every migration that is not applied yet.
	UpCommand = "--migration"
	// DownCommand rolls back the latest migration, or, with a version after
	// it, every migration newer than that version.
	DownCommand = "--rollback-migration"

	migrationsDir = "migrations"
)

// IsCommand reports whether the first argument of the program asks for a
// migration.
func IsCommand(arg string) bool { return arg == UpCommand || arg == DownCommand }

// Process runs a migration command against the database at the given URL.
// The arguments are the command and what follows it. The files must hold the
// migrations in the folder "migrations".
func Process(ctx context.Context, files fs.FS, databaseURL string, arguments []string) error {
	if len(arguments) == 0 || !IsCommand(arguments[0]) {
		return errors.New("migrations: unknown command")
	}
	if databaseURL == "" {
		return errors.New("migrations: DATABASE_URL is not set")
	}
	provider, err := newProvider(files, databaseURL)
	if err != nil {
		return err
	}
	defer provider.Close()

	var results []*goose.MigrationResult
	switch {
	case arguments[0] == UpCommand:
		if results, err = provider.Up(ctx); err != nil {
			return fmt.Errorf("migrations: failed to apply up migrations: %w", err)
		}
	case len(arguments) > 1:
		version, err := strconv.ParseInt(arguments[1], 10, 64)
		if err != nil {
			return fmt.Errorf("migrations: failed to parse down migration version: %w", err)
		}
		if results, err = provider.DownTo(ctx, version); err != nil {
			return fmt.Errorf("migrations: failed to apply down migrations to version %d: %w", version, err)
		}
	default:
		result, err := provider.Down(ctx)
		if errors.Is(err, goose.ErrNoNextVersion) {
			break // nothing is applied, so there is nothing to roll back
		}
		if err != nil {
			return fmt.Errorf("migrations: failed to apply down migrations: %w", err)
		}
		results = append(results, result)
	}
	for _, result := range results {
		fmt.Println(result)
	}
	version, err := provider.GetDBVersion(ctx)
	if err != nil {
		return fmt.Errorf("migrations: read the database version: %w", err)
	}
	fmt.Printf("%d migration(s) run, the database is at version %d\n", len(results), version)
	return nil
}

// Up applies every migration that is not applied yet.
func Up(ctx context.Context, files fs.FS, databaseURL string) error {
	provider, err := newProvider(files, databaseURL)
	if err != nil {
		return err
	}
	defer provider.Close()
	if _, err := provider.Up(ctx); err != nil {
		return fmt.Errorf("migrations: failed to apply up migrations: %w", err)
	}
	return nil
}

func newProvider(files fs.FS, databaseURL string) (*goose.Provider, error) {
	dir, err := fs.Sub(files, migrationsDir)
	if err != nil {
		return nil, fmt.Errorf("migrations: open the migrations folder: %w", err)
	}
	db, err := sql.Open("pgx", databaseURL)
	if err != nil {
		return nil, fmt.Errorf("migrations: failed to open database connection: %w", err)
	}
	provider, err := goose.NewProvider(goose.DialectPostgres, db, dir)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("migrations: failed to set up goose: %w", err)
	}
	return provider, nil
}
