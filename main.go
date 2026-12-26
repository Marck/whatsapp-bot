// Command whatsapp-bot removes and blocks people who join a WhatsApp community
// or group with a phone number that is not allowed.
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

	"go.mau.fi/whatsmeow"
	"go.mau.fi/whatsmeow/store"
	"go.mau.fi/whatsmeow/store/sqlstore"
	"go.mau.fi/whatsmeow/types/events"
)

// restartDelay keeps a restart policy from hammering WhatsApp after a fatal error.
const restartDelay = time.Minute

func main() {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(2)
	}
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		os.Exit(healthcheck(cfg.HealthPort))
	}
	log := slog.New(slog.NewTextHandler(os.Stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, cfg, log); err != nil {
		log.Error("stopped", "error", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg *Config, log *slog.Logger) error {
	db, err := openDB(cfg.DataDir)
	if err != nil {
		return err
	}
	defer func() { _ = db.Close() }()
	waLogger := slogAdapter{log.With("module", "whatsapp")}
	container := sqlstore.NewWithDB(db, "sqlite3", waLogger)
	if err := container.Upgrade(ctx); err != nil {
		return fmt.Errorf("prepare session database: %w", err)
	}
	device, err := container.GetFirstDevice(ctx)
	if err != nil {
		return fmt.Errorf("read session: %w", err)
	}

	// WhatsApp refuses clients that report an old version. Asking for the
	// current one keeps the bot working longer without an update.
	if version, err := whatsmeow.GetLatestVersion(ctx, &http.Client{Timeout: 15 * time.Second}); err != nil {
		log.Warn("cannot look up the current WhatsApp version, using the built-in one", "error", err)
	} else {
		store.SetWAVersion(*version)
	}
	store.SetOSInfo("whatsapp-bot", [3]uint32{1, 0, 0}) // name under "Linked devices"

	cli := whatsmeow.NewClient(device, waLogger)
	cli.InitialAutoReconnect = true
	cli.ManualHistorySyncDownload = true // old chats are not needed

	guard := NewGuard(cfg, waClient{cli}, log)
	fatal := make(chan error, 1)
	cli.AddEventHandler(func(evt any) { handleEvent(evt, guard, log, fatal) })

	server := healthServer(cfg.HealthPort, func() bool { return cli.IsConnected() && cli.IsLoggedIn() })
	go func() {
		if err := server.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
			report(fatal, fmt.Errorf("health endpoint: %w", err))
		}
	}()
	defer func() { _ = server.Close() }()

	if cli.Store.ID == nil {
		codes, err := cli.GetQRChannel(ctx)
		if err != nil {
			return fmt.Errorf("start linking: %w", err)
		}
		go func() {
			if err := link(ctx, cli, codes, cfg.PairPhone, os.Stdout, log); err != nil {
				report(fatal, err)
			}
		}()
	}
	if err := cli.Connect(); err != nil {
		return fmt.Errorf("connect to WhatsApp: %w", err)
	}
	defer cli.Disconnect()
	go guard.Run(ctx)

	select {
	case <-ctx.Done():
		log.Info("shutting down")
		return nil
	case err := <-fatal:
		delay := restartDelay
		var ended disconnectError
		if errors.As(err, &ended) {
			if ban, ok := ended.PermanentDisconnect.(*events.TemporaryBan); ok && ban.Expire > delay {
				delay = ban.Expire
			}
		}
		log.Error("WhatsApp connection ended, exiting after a pause", "error", err, "pause", delay)
		sleep(ctx, delay)
		return err
	}
}

func handleEvent(evt any, guard *Guard, log *slog.Logger, fatal chan<- error) {
	switch e := evt.(type) {
	case *events.Connected:
		log.Info("connected to WhatsApp")
		guard.Reload()
	case *events.JoinedGroup: // the bot itself was added somewhere
		guard.Reload()
	case *events.GroupInfo:
		if e.Link != nil || e.Unlink != nil || len(e.Promote) > 0 || len(e.Demote) > 0 {
			guard.Reload()
		}
		if len(e.Join) > 0 {
			guard.Joined(e.JID, e.Join)
		}
	case events.PermanentDisconnect:
		report(fatal, disconnectError{e})
	}
}

// disconnectError is a disconnect that whatsmeow does not recover from itself.
type disconnectError struct{ events.PermanentDisconnect }

func (e disconnectError) Error() string {
	reason := e.PermanentDisconnectDescription()
	switch e.PermanentDisconnect.(type) {
	case *events.LoggedOut:
		return reason + ": the device was unlinked, link it again after the restart"
	case *events.ClientOutdated:
		return reason + ": update whatsmeow and rebuild if a restart does not help, see the README"
	case *events.StreamReplaced:
		return reason + ": another copy of the bot uses the same session"
	}
	return reason
}

func report(fatal chan<- error, err error) {
	select {
	case fatal <- err:
	default: // the first error is already being handled
	}
}
