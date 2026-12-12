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
	var missing []error
	for _, f := range []struct {
		name  string
		empty bool
	}{
		{"engine", s.Engine == ""}, {"host", s.Host == ""}, {"port", s.Port == 0},
		{"username", s.Username == ""}, {"password", s.Password == ""}, {"dbname", s.DBName == ""},
	} {
		if f.empty {
			missing = append(missing, fmt.Errorf("database secret: missing %s", f.name))
		}
	}
	if len(missing) > 0 {
		return Config{}, errors.Join(missing...)
	}
	return Config{Host: s.Host, Port: s.Port, User: s.Username, Password: s.Password, DBName: s.DBName}, nil
}

// Connect verifies the server against the embedded RDS CA bundle only.
func Connect(ctx context.Context, c Config) (*pgx.Conn, error) {
	u := url.URL{
		Scheme:   "postgres",
		User:     url.UserPassword(c.User, c.Password),
		Host:     net.JoinHostPort(c.Host, strconv.Itoa(c.Port)),
		Path:     "/" + c.DBName,
		RawQuery: "sslmode=verify-full",
	}
	cfg, err := pgx.ParseConfig(u.String())
	if err != nil {
		return nil, fmt.Errorf("database config: %w", err)
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(rdsCA) {
		return nil, errors.New("embedded RDS CA bundle has no certificates")
	}
	cfg.TLSConfig.RootCAs = roots
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("connect to %s: %w", c.Host, err)
	}
	return conn, nil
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
