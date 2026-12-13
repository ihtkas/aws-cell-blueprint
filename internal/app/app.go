// Package app holds the start-up steps the app binaries share.
package app

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ihtkas/aws-cell-blueprint/internal/migrate"
	"github.com/ihtkas/aws-cell-blueprint/internal/pg"
)

// Env returns the named variables, or an error naming every one that is unset.
func Env(names ...string) (map[string]string, error) {
	vals := map[string]string{}
	var missing []string
	for _, n := range names {
		v := os.Getenv(n)
		if v == "" {
			missing = append(missing, n)
		}
		vals[n] = v
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing environment: %s", strings.Join(missing, ", "))
	}
	return vals, nil
}

// AWSConfig loads the task's AWS config and requires a region.
func AWSConfig(ctx context.Context) (aws.Config, error) {
	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return aws.Config{}, err
	}
	if cfg.Region == "" {
		return aws.Config{}, errors.New("no AWS region configured")
	}
	return cfg, nil
}

func dbConfig(ctx context.Context, cfg aws.Config, secretID string) (pg.Config, error) {
	s, err := pg.SecretString(ctx, secretsmanager.NewFromConfig(cfg), secretID)
	if err != nil {
		return pg.Config{}, err
	}
	return pg.ConfigFromSecret(s)
}

// Connect opens one connection as the database user in secretID.
func Connect(ctx context.Context, cfg aws.Config, secretID string) (*pgx.Conn, error) {
	c, err := dbConfig(ctx, cfg, secretID)
	if err != nil {
		return nil, err
	}
	return pg.Connect(ctx, c)
}

// Pool opens a connection pool as the database user in secretID.
func Pool(ctx context.Context, cfg aws.Config, secretID string) (*pgxpool.Pool, error) {
	c, err := dbConfig(ctx, cfg, secretID)
	if err != nil {
		return nil, err
	}
	return pg.Pool(ctx, c)
}

// Listen serves until ctx ends, then lets requests in flight finish.
func Listen(ctx context.Context, addr string, h http.Handler) error {
	srv := &http.Server{Addr: addr, Handler: h, ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	slog.Info("serving", "addr", addr)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	sctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := srv.Shutdown(sctx); err != nil {
		return err
	}
	if err := <-errc; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

// Migrate applies the *.sql files under migrations/ in fsys as the user in
// DB_SECRET_ID.
func Migrate(ctx context.Context, fsys fs.FS) (err error) {
	e, err := Env("DB_SECRET_ID")
	if err != nil {
		return err
	}
	cfg, err := AWSConfig(ctx)
	if err != nil {
		return err
	}
	conn, err := Connect(ctx, cfg, e["DB_SECRET_ID"])
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close(context.Background())) }()
	sub, err := fs.Sub(fsys, "migrations")
	if err != nil {
		return err
	}
	return migrate.Run(ctx, conn, sub)
}
