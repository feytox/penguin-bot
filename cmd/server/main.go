package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tgbot "github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"

	"github.com/feytox/penguin-bot/internal/bot"
	"github.com/feytox/penguin-bot/internal/hub"
	"github.com/feytox/penguin-bot/internal/llm/registry"
	"github.com/feytox/penguin-bot/internal/secrets"
	"github.com/feytox/penguin-bot/internal/store"
	"github.com/feytox/penguin-bot/internal/tlsutil"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	if err := run(logger); err != nil {
		logger.Error("server terminated with error", "err", err)
		os.Exit(1)
	}
}

func run(logger *slog.Logger) error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	box, err := secrets.New(cfg.MasterKey)
	if err != nil {
		return fmt.Errorf("init encryption box: %w", err)
	}

	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, "penguin.db"), store.WithEncryptionBox(box))
	if err != nil {
		return fmt.Errorf("open store: %w", err)
	}

	defer func() {
		_ = st.Close()
	}()

	var (
		tlsConfig *tls.Config
		certPin   string
	)

	if cfg.TLSMode == tlsModeAuto {
		certPath := filepath.Join(cfg.DataDir, "tls.crt")
		keyPath := filepath.Join(cfg.DataDir, "tls.key")

		cert, pin, tlsErr := tlsutil.EnsureSelfSigned(certPath, keyPath)
		if tlsErr != nil {
			return fmt.Errorf("ensure tls certificate: %w", tlsErr)
		}

		tlsConfig = tlsutil.ServerTLSConfig(cert)
		certPin = pin
		logger.Info("tls enabled with self-signed certificate", "sha256_pin", certPin)
	}

	h := hub.New(st, logger)
	defer h.Close()

	mux := http.NewServeMux()
	mux.Handle("/ws", h)
	mux.HandleFunc("/healthz", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})

	httpServer := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           mux,
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
	}

	var botHandler *bot.Handler

	tg, err := tgbot.New(
		cfg.TelegramToken,
		tgbot.WithDefaultHandler(func(updateCtx context.Context, _ *tgbot.Bot, update *models.Update) {
			if botHandler != nil {
				botHandler.HandleUpdate(updateCtx, update)
			}
		}),
	)
	if err != nil {
		return fmt.Errorf("init telegram bot: %w", err)
	}

	llmReg := registry.New()

	botHandler, err = bot.NewHandler(tg, st, h, bot.Config{
		AllowedUserIDs: cfg.AllowedUserIDs,
		PublicWSURL:    cfg.PublicWSURL(),
		CertPin:        certPin,
		LLMRegistry:    llmReg,
	}, logger)
	if err != nil {
		return fmt.Errorf("init bot handler: %w", err)
	}

	serverErrCh := make(chan error, 1)

	go func() {
		var serveErr error
		if tlsConfig != nil {
			serveErr = httpServer.ListenAndServeTLS("", "")
		} else {
			serveErr = httpServer.ListenAndServe()
		}

		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			serverErrCh <- serveErr
		}

		close(serverErrCh)
	}()

	logger.Info("server started", "listen_addr", cfg.ListenAddr, "public_ws_url", cfg.PublicWSURL())

	botDone := make(chan struct{})

	go func() {
		tg.Start(ctx)
		close(botDone)
	}()

	var runErr error

	select {
	case <-ctx.Done():
	case srvErr := <-serverErrCh:
		if srvErr != nil {
			runErr = fmt.Errorf("http server failed: %w", srvErr)

			stop()
		}
	}

	h.Close()

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	if shutdownErr := httpServer.Shutdown(shutdownCtx); shutdownErr != nil && runErr == nil {
		runErr = fmt.Errorf("shutdown http server: %w", shutdownErr)
	}

	<-botDone

	return runErr
}
