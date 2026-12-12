// Command orders is a mock service: an HTTP API over a database that sends
// each new order to a queue.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/secretsmanager"
	"github.com/aws/aws-sdk-go-v2/service/sqs"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/ihtkas/aws-cell-blueprint/internal/app"
	"github.com/ihtkas/aws-cell-blueprint/internal/s2s"
	"github.com/ihtkas/aws-cell-blueprint/internal/secrets"
)

//go:embed migrations/*.sql
var migrations embed.FS

func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	err := run(ctx, os.Args[1:])
	stop()
	if err != nil {
		slog.Error("orders failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: orders serve | migrate | ops <job> --k=v")
	}
	switch args[0] {
	case "serve":
		return serve(ctx)
	case "migrate":
		return app.Migrate(ctx, migrations)
	case "ops":
		if len(args) < 2 {
			return errors.New("usage: orders ops <job> --k=v")
		}
		return ops(ctx, args[1], args[2:])
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func serve(ctx context.Context) error {
	e, err := app.Env("APP_ENV", "SECRET_PARTS", "DB_SECRET_ID", "PORT", "S2S_CALLERS", "QUEUE_URL")
	if err != nil {
		return err
	}
	cfg, err := app.AWSConfig(ctx)
	if err != nil {
		return err
	}
	if _, err := secrets.Load(ctx, secretsmanager.NewFromConfig(cfg), strings.Split(e["SECRET_PARTS"], ",")); err != nil {
		return err
	}
	verifier, err := s2s.NewVerifier(ctx, sts.NewFromConfig(cfg), "orders", e["APP_ENV"], cfg.Region, strings.Split(e["S2S_CALLERS"], ","))
	if err != nil {
		return err
	}
	pool, err := app.Pool(ctx, cfg, e["DB_SECRET_ID"])
	if err != nil {
		return err
	}
	defer pool.Close()

	a := &api{db: pool, sqs: sqs.NewFromConfig(cfg), queueURL: e["QUEUE_URL"]}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	mux.Handle("POST /orders", http.MaxBytesHandler(http.HandlerFunc(a.create), 1<<20))
	mux.HandleFunc("GET /orders/{id}", a.get)
	mux.Handle("GET /internal/orders/{id}", verifier.Middleware(http.HandlerFunc(a.get)))
	return app.Listen(ctx, ":"+e["PORT"], mux)
}

type api struct {
	db       *pgxpool.Pool
	sqs      *sqs.Client
	queueURL string
}

type order struct {
	ID          int64     `json:"id"`
	Item        string    `json:"item"`
	AmountCents int64     `json:"amount_cents"`
	CreatedAt   time.Time `json:"created_at"`
}

func (a *api) create(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Item        string `json:"item"`
		AmountCents int64  `json:"amount_cents"`
	}
	if err := json.NewDecoder(r.Body).Decode(&in); err != nil || in.Item == "" || in.AmountCents <= 0 {
		http.Error(w, `want {"item":string,"amount_cents":int > 0}`, http.StatusBadRequest)
		return
	}
	var id int64
	err := a.db.QueryRow(r.Context(), `insert into orders (item, amount_cents) values ($1, $2) returning id`, in.Item, in.AmountCents).Scan(&id)
	if err != nil {
		internalError(w, r, "insert order", err)
		return
	}
	// A real service would write the message to an outbox in the insert's
	// transaction; this mock doesn't, so a failed send leaves an uncharged order.
	msg, err := json.Marshal(map[string]int64{"order_id": id})
	if err != nil {
		internalError(w, r, "encode message", err)
		return
	}
	if _, err := a.sqs.SendMessage(r.Context(), &sqs.SendMessageInput{QueueUrl: &a.queueURL, MessageBody: aws.String(string(msg))}); err != nil {
		internalError(w, r, "send order", err)
		return
	}
	writeJSON(w, r, http.StatusCreated, map[string]int64{"order_id": id})
}

func (a *api) get(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil {
		http.Error(w, "bad id", http.StatusBadRequest)
		return
	}
	var o order
	err = a.db.QueryRow(r.Context(), `select id, item, amount_cents, created_at from orders where id = $1`, id).
		Scan(&o.ID, &o.Item, &o.AmountCents, &o.CreatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		http.NotFound(w, r)
		return
	}
	if err != nil {
		internalError(w, r, "get order", err)
		return
	}
	writeJSON(w, r, http.StatusOK, o)
}

func internalError(w http.ResponseWriter, r *http.Request, msg string, err error) {
	slog.ErrorContext(r.Context(), msg, "error", err)
	http.Error(w, "internal error", http.StatusInternalServerError)
}

func writeJSON(w http.ResponseWriter, r *http.Request, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		slog.ErrorContext(r.Context(), "write response", "error", err)
	}
}

func ops(ctx context.Context, job string, args []string) (err error) {
	if job != "count-orders" {
		return fmt.Errorf("unknown ops job %q", job)
	}
	flags := flag.NewFlagSet(job, flag.ContinueOnError)
	since := flags.String("since", "", "count orders created on or after this date, YYYY-MM-DD")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	day, err := time.Parse(time.DateOnly, *since)
	if err != nil {
		return fmt.Errorf("--since must be YYYY-MM-DD: %w", err)
	}
	e, err := app.Env("DB_SECRET_ID")
	if err != nil {
		return err
	}
	cfg, err := app.AWSConfig(ctx)
	if err != nil {
		return err
	}
	conn, err := app.Connect(ctx, cfg, e["DB_SECRET_ID"])
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, conn.Close(context.Background())) }()
	var n int64
	if err := conn.QueryRow(ctx, `select count(*) from orders where created_at >= $1`, day).Scan(&n); err != nil {
		return err
	}
	slog.Info("orders counted", "since", *since, "count", n)
	return nil
}
