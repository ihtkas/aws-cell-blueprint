// Command db-bootstrap creates the databases, users and grants of the services
// placed on one RDS instance, and writes each user's password into its secret.
// It skips what already exists, so it is safe to run again.
package main

import (
	"context"
	"crypto/hmac"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"regexp"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/rds"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	smtypes "github.com/aws/aws-sdk-go-v2/service/secretsmanager/types"
	"github.com/jackc/pgx/v5"

	"github.com/ihtkas/aws-cell-blueprint/internal/pg"
)

var serviceName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)

// Postgres truncates identifiers past 63 bytes; the longest suffix is "_migration".
const maxServiceLen = 63 - len("_migration")

var userKinds = []string{"migration", "app", "ops"}

func validateService(s string) error {
	if !serviceName.MatchString(s) || len(s) > maxServiceLen {
		return fmt.Errorf("service name %q must match %s and be at most %d characters", s, serviceName, maxServiceLen)
	}
	return nil
}

func dbName(service string) string {
	return strings.ReplaceAll(service, "-", "_")
}

type action string

const (
	skip   action = "skipped"
	create action = "created"
	reset  action = "reset"
)

// decide picks what to do with a database user. A role whose secret has no
// value has a password nobody holds, so it gets a new one.
func decide(roleExists, secretHasValue bool) action {
	switch {
	case !roleExists:
		return create
	case !secretHasValue:
		return reset
	default:
		return skip
	}
}

type userSecret struct {
	Engine   string `json:"engine"`
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Username string `json:"username"`
	Password string `json:"password"`
	DBName   string `json:"dbname"`
}

type bootstrap struct {
	log    *slog.Logger
	sm     *secretsmanager.Client
	conn   *pgx.Conn
	master pg.Config
	env    string
}

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	if err := run(context.Background(), log); err != nil {
		log.Error("db-bootstrap failed", "error", err.Error())
		os.Exit(1)
	}
}

func run(ctx context.Context, log *slog.Logger) error {
	env, instance, list := os.Getenv("APP_ENV"), os.Getenv("DB_INSTANCE"), os.Getenv("SERVICES")
	if env == "" || instance == "" || list == "" {
		return errors.New("APP_ENV, DB_INSTANCE and SERVICES must all be set")
	}
	services := strings.Split(list, ",")
	for _, s := range services {
		if err := validateService(s); err != nil {
			return err
		}
	}

	cfg, err := config.LoadDefaultConfig(ctx)
	if err != nil {
		return err
	}
	out, err := rds.NewFromConfig(cfg).DescribeDBInstances(ctx, &rds.DescribeDBInstancesInput{DBInstanceIdentifier: &instance})
	if err != nil {
		return err
	}
	if len(out.DBInstances) != 1 {
		return fmt.Errorf("found %d instances named %s", len(out.DBInstances), instance)
	}
	db := out.DBInstances[0]
	if db.Endpoint == nil || db.MasterUserSecret == nil {
		return fmt.Errorf("instance %s has no endpoint or RDS-managed master secret yet", instance)
	}

	sm := secretsmanager.NewFromConfig(cfg)
	sv, err := sm.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: db.MasterUserSecret.SecretArn})
	if err != nil {
		return fmt.Errorf("master secret: %w", err)
	}
	var creds struct{ Username, Password string }
	if err := json.Unmarshal([]byte(aws.ToString(sv.SecretString)), &creds); err != nil {
		return fmt.Errorf("master secret: %w", err)
	}
	master := pg.Config{
		Host:     aws.ToString(db.Endpoint.Address),
		Port:     int(aws.ToInt32(db.Endpoint.Port)),
		User:     creds.Username,
		Password: creds.Password,
		DBName:   "postgres",
	}
	conn, err := pg.Connect(ctx, master)
	if err != nil {
		return err
	}
	b := &bootstrap{log: log, sm: sm, conn: conn, master: master, env: env}
	for _, s := range services {
		if err = b.service(ctx, s); err != nil {
			err = fmt.Errorf("service %s: %w", s, err)
			break
		}
	}
	return errors.Join(err, conn.Close(ctx))
}

func ident(name string) string {
	return pgx.Identifier{name}.Sanitize()
}

func (b *bootstrap) service(ctx context.Context, svc string) error {
	db := dbName(svc)
	var exists bool
	if err := b.conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_database WHERE datname = $1)", db).Scan(&exists); err != nil {
		return err
	}
	if exists {
		b.log.Info("database", "action", skip, "database", db)
	} else {
		if _, err := b.conn.Exec(ctx, "CREATE DATABASE "+ident(db)); err != nil {
			return err
		}
		b.log.Info("database", "action", create, "database", db)
	}
	if _, err := b.conn.Exec(ctx, "REVOKE CONNECT ON DATABASE "+ident(db)+" FROM PUBLIC"); err != nil {
		return err
	}

	var roles []string
	for _, kind := range userKinds {
		role := db + "_" + kind
		if err := b.user(ctx, svc, db, kind, role); err != nil {
			return fmt.Errorf("user %s: %w", role, err)
		}
		roles = append(roles, ident(role))
	}
	migration, app, ops := roles[0], roles[1], roles[2]
	if _, err := b.conn.Exec(ctx, "GRANT CONNECT ON DATABASE "+ident(db)+" TO "+strings.Join(roles, ", ")); err != nil {
		return err
	}
	// ALTER DEFAULT PRIVILEGES FOR ROLE needs membership in that role, and
	// the RDS master user is not a superuser.
	if _, err := b.conn.Exec(ctx, "GRANT "+migration+" TO CURRENT_USER"); err != nil {
		return err
	}

	dbConf := b.master
	dbConf.DBName = db
	dbConn, err := pg.Connect(ctx, dbConf)
	if err != nil {
		return err
	}
	for _, stmt := range []string{
		// migrate keeps its bookkeeping here, outside the app's default
		// privileges, which cover public only.
		"CREATE SCHEMA IF NOT EXISTS migrations AUTHORIZATION " + migration,
		"REVOKE ALL ON SCHEMA public FROM PUBLIC",
		"GRANT USAGE, CREATE ON SCHEMA public TO " + migration,
		"GRANT USAGE ON SCHEMA public TO " + app + ", " + ops,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + migration + " IN SCHEMA public GRANT SELECT, INSERT, UPDATE, DELETE ON TABLES TO " + app,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + migration + " IN SCHEMA public GRANT USAGE, SELECT ON SEQUENCES TO " + app,
		"ALTER DEFAULT PRIVILEGES FOR ROLE " + migration + " IN SCHEMA public GRANT SELECT ON TABLES TO " + ops,
	} {
		if _, err = dbConn.Exec(ctx, stmt); err != nil {
			break
		}
	}
	if err != nil {
		err = fmt.Errorf("grants in %s: %w", db, err)
	}
	if err := errors.Join(err, dbConn.Close(ctx)); err != nil {
		return err
	}
	b.log.Info("grants", "action", "applied", "database", db)
	return nil
}

func (b *bootstrap) user(ctx context.Context, svc, db, kind, role string) error {
	secretID := fmt.Sprintf("%s/db/%s/%s", b.env, svc, kind)
	var exists bool
	if err := b.conn.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM pg_roles WHERE rolname = $1)", role).Scan(&exists); err != nil {
		return err
	}
	hasValue := true
	_, err := b.sm.GetSecretValue(ctx, &secretsmanager.GetSecretValueInput{SecretId: &secretID})
	var notFound *smtypes.ResourceNotFoundException
	switch {
	case errors.As(err, &notFound):
		hasValue = false
	case err != nil:
		return fmt.Errorf("secret %s: %w", secretID, err)
	}

	act := decide(exists, hasValue)
	if act == skip {
		b.log.Info("user", "action", act, "role", role, "secret", secretID)
		return nil
	}
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return err
	}
	password := hex.EncodeToString(raw)
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return err
	}
	verifier, err := scramVerifier(password, salt)
	if err != nil {
		return err
	}
	verb := "CREATE"
	if act == reset {
		verb = "ALTER"
	}
	// Role statements take no bind parameters, so the password goes in as a
	// literal. Sending the SCRAM verifier keeps the password itself out of
	// any Postgres log line that quotes the statement.
	if _, err := b.conn.Exec(ctx, verb+" ROLE "+ident(role)+" LOGIN PASSWORD "+quoteLiteral(verifier)); err != nil {
		return fmt.Errorf("%s role: %w", strings.ToLower(verb), err)
	}
	value, err := json.Marshal(userSecret{
		Engine:   "postgres",
		Host:     b.master.Host,
		Port:     b.master.Port,
		Username: role,
		Password: password,
		DBName:   db,
	})
	if err != nil {
		return err
	}
	if _, err := b.sm.PutSecretValue(ctx, &secretsmanager.PutSecretValueInput{SecretId: &secretID, SecretString: aws.String(string(value))}); err != nil {
		return fmt.Errorf("secret %s: %w", secretID, err)
	}
	b.log.Info("user", "action", act, "role", role, "secret", secretID)
	return nil
}

const scramIterations = 4096

// scramVerifier returns the SCRAM-SHA-256 verifier Postgres stores for
// password (RFC 5802, RFC 7677). The password is ASCII, so SASLprep leaves it
// unchanged.
func scramVerifier(password string, salt []byte) (string, error) {
	salted, err := pbkdf2.Key(sha256.New, password, salt, scramIterations, sha256.Size)
	if err != nil {
		return "", err
	}
	clientKey := hmacSHA256(salted, "Client Key")
	storedKey := sha256.Sum256(clientKey)
	serverKey := hmacSHA256(salted, "Server Key")
	b64 := base64.StdEncoding.EncodeToString
	return fmt.Sprintf("SCRAM-SHA-256$%d:%s$%s:%s", scramIterations, b64(salt), b64(storedKey[:]), b64(serverKey)), nil
}

func hmacSHA256(key []byte, msg string) []byte {
	h := hmac.New(sha256.New, key)
	h.Write([]byte(msg))
	return h.Sum(nil)
}

// quoteLiteral quotes s as a Postgres string literal, for
// standard_conforming_strings = on, the default since Postgres 9.1.
func quoteLiteral(s string) string {
	return "'" + strings.ReplaceAll(s, "'", "''") + "'"
}
