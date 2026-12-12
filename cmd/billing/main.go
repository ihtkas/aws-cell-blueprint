// Command billing is a mock worker: it reads new orders from a queue, looks
// each up in orders and records a charge.
package main

import (
	"context"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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
		slog.Error("billing failed", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string) error {
	if len(args) == 0 {
		return errors.New("usage: billing serve | migrate")
	}
	switch args[0] {
	case "serve":
		return serve(ctx)
	case "migrate":
		return app.Migrate(ctx, migrations)
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func serve(ctx context.Context) error {
	e, err := app.Env("SECRET_PARTS", "DB_SECRET_ID", "PORT", "QUEUE_URL", "ORDERS_URL")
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
	pool, err := app.Pool(ctx, cfg, e["DB_SECRET_ID"])
	if err != nil {
		return err
	}
	defer pool.Close()

	w := &worker{
		db:        pool,
		sqs:       sqs.NewFromConfig(cfg),
		tokens:    s2s.NewTokenSource(sts.NewPresignClient(sts.NewFromConfig(cfg))),
		http:      &http.Client{Timeout: 10 * time.Second},
		queueURL:  e["QUEUE_URL"],
		ordersURL: strings.TrimSuffix(e["ORDERS_URL"], "/"),
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })

	// Whichever of the server and the poller stops first stops the other.
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	errc := make(chan error, 2)
	go func() { errc <- app.Listen(ctx, ":"+e["PORT"], mux) }()
	go func() { errc <- w.poll(ctx) }()
	first := <-errc
	cancel()
	return errors.Join(first, <-errc)
}

type worker struct {
	db        *pgxpool.Pool
	sqs       *sqs.Client
	tokens    *s2s.TokenSource
	http      *http.Client
	queueURL  string
	ordersURL string
}

// poll handles messages until ctx ends. A message that fails stays on the
// queue; SQS delivers it again and moves it to the DLQ after 5 receives.
func (w *worker) poll(ctx context.Context) error {
	for {
		out, err := w.sqs.ReceiveMessage(ctx, &sqs.ReceiveMessageInput{
			QueueUrl: &w.queueURL,
			// One at a time, so handling never outlives the 60-second visibility.
			MaxNumberOfMessages: 1,
			WaitTimeSeconds:     20,
		})
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			return fmt.Errorf("receive: %w", err)
		}
		for _, m := range out.Messages {
			if err := w.handle(ctx, aws.ToString(m.Body)); err != nil {
				slog.ErrorContext(ctx, "message failed", "message_id", aws.ToString(m.MessageId), "error", err)
				continue
			}
			// Not fatal: SQS delivers it again and the charge insert is idempotent.
			if _, err := w.sqs.DeleteMessage(ctx, &sqs.DeleteMessageInput{QueueUrl: &w.queueURL, ReceiptHandle: m.ReceiptHandle}); err != nil {
				slog.ErrorContext(ctx, "delete message", "message_id", aws.ToString(m.MessageId), "error", err)
			}
		}
	}
}

func (w *worker) handle(ctx context.Context, body string) error {
	var msg struct {
		OrderID int64 `json:"order_id"`
	}
	if err := json.Unmarshal([]byte(body), &msg); err != nil {
		return fmt.Errorf("decode message: %w", err)
	}
	amount, err := w.orderAmount(ctx, msg.OrderID)
	if err != nil {
		return err
	}
	if _, err := w.db.Exec(ctx, `insert into charges (order_id, amount_cents) values ($1, $2) on conflict do nothing`, msg.OrderID, amount); err != nil {
		return fmt.Errorf("insert charge: %w", err)
	}
	slog.InfoContext(ctx, "order charged", "order_id", msg.OrderID)
	return nil
}

func (w *worker) orderAmount(ctx context.Context, id int64) (int64, error) {
	tok, err := w.tokens.Token(ctx, "orders")
	if err != nil {
		return 0, fmt.Errorf("s2s token: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, w.ordersURL+"/internal/orders/"+strconv.FormatInt(id, 10), nil)
	if err != nil {
		return 0, err
	}
	req.Header.Set(s2s.Header, tok)
	resp, err := w.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("get order %d: %w", id, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<10))
		return 0, errors.Join(fmt.Errorf("get order %d: status %d: %s", id, resp.StatusCode, b), err)
	}
	var o struct {
		AmountCents int64 `json:"amount_cents"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&o); err != nil {
		return 0, fmt.Errorf("decode order %d: %w", id, err)
	}
	return o.AmountCents, nil
}
