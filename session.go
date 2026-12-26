package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/mdp/qrterminal/v4"
	"go.mau.fi/whatsmeow"
	waLog "go.mau.fi/whatsmeow/util/log"
	_ "modernc.org/sqlite"
)

// openDB opens the session database. Whoever has this file controls the linked
// WhatsApp account, so only the bot user may read it.
func openDB(dir string) (*sql.DB, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	path := filepath.Join(dir, "session.db")
	file, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("the data directory must be writable for the bot: %w", err)
	}
	if err := file.Close(); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+path+"?_pragma=foreign_keys(1)&_pragma=busy_timeout(10000)&_txlock=immediate")
}

// link shows what is needed to link the bot to a WhatsApp account: a QR code,
// or a pairing code when pairPhone is set.
func link(ctx context.Context, cli *whatsmeow.Client, codes <-chan whatsmeow.QRChannelItem, pairPhone string, out io.Writer, log *slog.Logger) error {
	asked := false
	for item := range codes {
		switch item.Event {
		case whatsmeow.QRChannelEventCode:
			if pairPhone == "" {
				_, _ = fmt.Fprintln(out, "\nWhatsApp > Settings > Linked devices > Link a device, then scan this code:")
				qrterminal.GenerateHalfBlock(item.Code, qrterminal.L, out)
				continue
			}
			if asked {
				continue
			}
			asked = true
			code, err := cli.PairPhone(ctx, pairPhone, true, whatsmeow.PairClientChrome, "Chrome (Linux)")
			if err != nil {
				return fmt.Errorf("request pairing code: %w", err)
			}
			_, _ = fmt.Fprintf(out, "\nWhatsApp > Settings > Linked devices > Link a device > Link with phone number instead, then enter: %s\n\n", code)
		case whatsmeow.QRChannelSuccess.Event:
			log.Info("linked")
			return nil
		case whatsmeow.QRChannelTimeout.Event:
			return errors.New("not linked in time (or no connection to WhatsApp), new codes follow after the restart")
		case whatsmeow.QRChannelEventError:
			return fmt.Errorf("linking failed: %w", item.Error)
		default:
			return fmt.Errorf("linking failed: %s", item.Event)
		}
	}
	return nil
}

func healthServer(port int, healthy func() bool) *http.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		if !healthy() {
			http.Error(w, "not connected to WhatsApp", http.StatusServiceUnavailable)
			return
		}
		_, _ = fmt.Fprintln(w, "ok")
	})
	return &http.Server{Addr: fmt.Sprintf(":%d", port), Handler: mux, ReadHeaderTimeout: 5 * time.Second}
}

// healthcheck asks a running bot for its health, for use inside the container.
func healthcheck(port int) int {
	client := &http.Client{Timeout: 5 * time.Second}
	resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/healthz", port))
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		fmt.Fprintln(os.Stderr, resp.Status)
		return 1
	}
	return 0
}

// slogAdapter lets whatsmeow log through slog.
type slogAdapter struct{ log *slog.Logger }

func (a slogAdapter) Errorf(msg string, args ...any) { a.log.Error(fmt.Sprintf(msg, args...)) }
func (a slogAdapter) Warnf(msg string, args ...any)  { a.log.Warn(fmt.Sprintf(msg, args...)) }
func (a slogAdapter) Infof(msg string, args ...any)  { a.log.Info(fmt.Sprintf(msg, args...)) }
func (a slogAdapter) Debugf(msg string, args ...any) { a.log.Debug(fmt.Sprintf(msg, args...)) }
func (a slogAdapter) Sub(module string) waLog.Logger {
	return slogAdapter{a.log.With("sub", module)}
}
