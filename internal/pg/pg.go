// Package pg connects to Postgres as a database user from its secret.
package pg

import (
	"context"
	"crypto/x509"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// From https://truststore.pki.rds.amazonaws.com/ap-southeast-1/ap-southeast-1-bundle.pem
//
//go:embed rds-ca-ap-southeast-1.pem
var rdsCA []byte

type Config struct {
	Host     string
	Port     int
	User     string
	Password string
	DBName   string
}

// ConfigFromSecret parses a secret in the format Secrets Manager rotation uses.
func ConfigFromSecret(secretString string) (Config, error) {
	var s struct {
		Engine   string `json:"engine"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		DBName   string `json:"dbname"`
	}
	if err := json.Unmarshal([]byte(secretString), &s); err != nil {
		return Config{}, fmt.Errorf("database secret: %w", err)
	}
	var errs []error
	for _, f := range []struct {
		name  string
		empty bool
	}{
		{"engine", s.Engine == ""}, {"host", s.Host == ""}, {"port", s.Port == 0},
		{"username", s.Username == ""}, {"password", s.Password == ""}, {"dbname", s.DBName == ""},
	} {
		if f.empty {
			errs = append(errs, fmt.Errorf("database secret: missing %s", f.name))
		}
	}
	if s.Engine != "" && s.Engine != "postgres" {
		errs = append(errs, fmt.Errorf("database secret: engine is %q, not postgres", s.Engine))
	}
	if len(errs) > 0 {
		return Config{}, errors.Join(errs...)
	}
	return Config{Host: s.Host, Port: s.Port, User: s.Username, Password: s.Password, DBName: s.DBName}, nil
}

// Connect opens one connection, for migrations and ops jobs.
func Connect(ctx context.Context, c Config) (*pgx.Conn, error) {
	cfg, err := pgx.ParseConfig(c.connString())
	if err != nil {
		return nil, fmt.Errorf("database config: %w", err)
	}
	if err := useRDSRoots(cfg); err != nil {
		return nil, err
	}
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", c.Host, err)
	}
	return conn, nil
}

// Pool opens a connection pool, for services.
func Pool(ctx context.Context, c Config) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(c.connString())
	if err != nil {
		return nil, fmt.Errorf("database config: %w", err)
	}
	if err := useRDSRoots(cfg.ConnConfig); err != nil {
		return nil, err
	}
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("pool for %s: %w", c.Host, err)
	}
	// The pool connects lazily; this makes a bad database fail the start.
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("connect to %s: %w", c.Host, err)
	}
	return pool, nil
}

func (c Config) connString() string {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, c.Password),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
		Path:     "/" + c.DBName,
		RawQuery: "sslmode=verify-full",
	}
	return u.String()
}

// useRDSRoots makes the server certificate verify against the embedded RDS
// CA bundle only, not the system roots.
func useRDSRoots(cfg *pgx.ConnConfig) error {
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rdsCA) {
		return errors.New("embedded RDS CA bundle has no certificates")
	}
	cfg.TLSConfig.RootCAs = roots
	return nil
}

// GetSecretValuer is satisfied by *secretsmanager.Client.
type GetSecretValuer interface {
	GetSecretValue(ctx context.Context, params *secretsmanager.GetSecretValueInput, optFns ...func(*secretsmanager.Options)) (*secretsmanager.GetSecretValueOutput, error)
}

// SecretString reads a database user secret.
func SecretString(ctx context.Context, client GetSecretValuer, id string) (string, error) {
	out, err := client.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: aws.String(id)})
	if err != nil {
		return "", fmt.Errorf("get secret %s: %w", id, err)
	}
	if out.SecretString == nil {
		return "", fmt.Errorf("secret %s has no string value", id)
	}
	return *out.SecretString, nil
}
