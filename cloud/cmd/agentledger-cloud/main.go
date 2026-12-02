// Command agentledger-cloud runs the hosted agentledger service.
//
//	agentledger-cloud serve              HTTP server + anchoring and usage schedulers
//	agentledger-cloud migrate            apply pending database migrations and exit
//	agentledger-cloud anchor-once        anchor every agent whose chain grew, then exit
//	agentledger-cloud report-usage-once  send unreported usage to Stripe, then exit
//
// Configuration is environment-only; see .env.example.
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shaoyanji/agentledger/cloud/internal/anchoring"
	"github.com/shaoyanji/agentledger/cloud/internal/billing"
	"github.com/shaoyanji/agentledger/cloud/internal/config"
	"github.com/shaoyanji/agentledger/cloud/internal/db"
	"github.com/shaoyanji/agentledger/cloud/internal/hedera"
	"github.com/shaoyanji/agentledger/cloud/internal/server"
	"github.com/shaoyanji/agentledger/cloud/internal/store"
	"github.com/shaoyanji/agentledger/pkg/anchor"
)

func main() {
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cmd, log); err != nil {
		log.Error("fatal", "cmd", cmd, "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cmd string, log *slog.Logger) error {
	if cmd == "-h" || cmd == "--help" || cmd == "help" {
		fmt.Println("usage: agentledger-cloud [serve|migrate|anchor-once|report-usage-once]")
		return nil
	}
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	pool, err := db.Open(ctx, cfg.DatabaseURL, "")
	if err != nil {
		return err
	}
	defer pool.Close()
	st := store.New(pool)

	switch cmd {
	case "migrate":
		done, err := db.Migrate(ctx, pool)
		log.Info("migrated", "applied", done)
		return err
	case "serve", "anchor-once", "report-usage-once":
	default:
		return fmt.Errorf("unknown command %q", cmd)
	}
	if err := ensureSchema(ctx, pool, cfg, log); err != nil {
		return err
	}
	anch, closeAnch, err := anchorer(cfg, st, log)
	if err != nil {
		return err
	}
	defer closeAnch()
	var bill billing.Client
	if cfg.BillingEnabled() {
		bill = billing.NewStripe(cfg.StripeSecretKey, cfg.StripeAPIBase)
	}

	switch cmd {
	case "anchor-once":
		if anch == nil {
			return errors.New("anchoring is not configured (set HEDERA_* or AGENTLEDGER_LOCAL_ANCHOR_DIR)")
		}
		n, err := anch.RunOnce(ctx)
		log.Info("anchored", "agents", n)
		return err
	case "report-usage-once":
		if bill == nil {
			return errors.New("billing is not configured (STRIPE_SECRET_KEY)")
		}
		n, err := billing.ReportUsage(ctx, st, bill, cfg.Plans.StripeMeterEventName)
		log.Info("usage reported", "orgs", n)
		return err
	}

	srv, err := server.New(server.Options{Config: cfg, Store: st, Billing: bill, Anchorer: anch, Log: log})
	if err != nil {
		return err
	}
	if anch != nil {
		go anch.Loop(ctx, cfg.AnchorInterval)
	}
	if bill != nil && cfg.Plans.StripeMeterEventName != "" {
		go every(ctx, cfg.UsageInterval, func() {
			if _, err := billing.ReportUsage(ctx, st, bill, cfg.Plans.StripeMeterEventName); err != nil {
				log.Error("usage report failed", "err", err)
			}
		})
	}
	go every(ctx, time.Hour, func() { _ = st.PurgeExpiredSessions(ctx) })

	hs := &http.Server{Addr: cfg.Addr, Handler: srv, ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout: 30 * time.Second, WriteTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second}
	errc := make(chan error, 1)
	go func() { errc <- hs.ListenAndServe() }()
	log.Info("listening", "addr", cfg.Addr, "base_url", cfg.BaseURL.String(),
		"billing", bill != nil, "anchoring", anch != nil)
	select {
	case err := <-errc:
		return err
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	return hs.Shutdown(shutdown)
}

// ensureSchema migrates when AGENTLEDGER_AUTO_MIGRATE=1 and otherwise refuses
// to start against an out-of-date schema.
func ensureSchema(ctx context.Context, pool *pgxpool.Pool, cfg *config.Config, log *slog.Logger) error {
	if cfg.AutoMigrate {
		done, err := db.Migrate(ctx, pool)
		if len(done) > 0 {
			log.Info("migrated", "applied", done)
		}
		return err
	}
	pending, err := db.Pending(ctx, pool)
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return fmt.Errorf("database has %d pending migrations; run `agentledger-cloud migrate` or set AGENTLEDGER_AUTO_MIGRATE=1", len(pending))
	}
	return nil
}

// anchorer picks Hedera when configured, else a local journal when
// AGENTLEDGER_LOCAL_ANCHOR_DIR is set (development), else nothing.
func anchorer(cfg *config.Config, st *store.Store, log *slog.Logger) (*anchoring.Anchorer, func(), error) {
	if cfg.HederaEnabled() {
		sub, err := hedera.NewSDKSubmitter(cfg.HederaNetwork, cfg.HederaOperatorID, cfg.HederaOperatorKey, cfg.HederaTopicID)
		if err != nil {
			return nil, func() {}, err
		}
		base := &hedera.Publisher{Submitter: sub, Network: cfg.HederaNetwork, TopicID: cfg.HederaTopicID}
		return &anchoring.Anchorer{Store: st, Log: log, Publisher: func(agent string) anchor.Publisher { return base.WithAgent(agent) }},
			func() { _ = sub.Close() }, nil
	}
	if path := os.Getenv("AGENTLEDGER_LOCAL_ANCHOR_DIR"); path != "" {
		p := &anchor.LocalPublisher{Dir: path}
		return &anchoring.Anchorer{Store: st, Log: log, Publisher: func(string) anchor.Publisher { return p }}, func() {}, nil
	}
	return nil, func() {}, nil
}

func every(ctx context.Context, d time.Duration, fn func()) {
	if d <= 0 {
		return
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			fn()
		}
	}
}
