// Command alert-chatops-bridge forwards Alertmanager webhooks to Bale,
// Telegram and Rocket.Chat.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/config"
	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/notify"
	"github.com/soheiltaherpoor/alert-chatops-bridge/internal/server"
)

var version = "dev"

const usage = `alert-chatops-bridge %s

Usage:
  alert-chatops-bridge serve        -config file.json    run the webhook server
  alert-chatops-bridge check-config -config file.json    validate the config and the environment, then exit
  alert-chatops-bridge test         -config file.json -receiver NAME
                                                         send one test message to a receiver
  alert-chatops-bridge version
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintf(os.Stderr, usage, version)
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		err = runServe(os.Args[2:])
	case "check-config":
		err = runCheck(os.Args[2:])
	case "test":
		err = runTest(os.Args[2:])
	case "version", "-v", "--version":
		fmt.Println(version)
	case "help", "-h", "--help":
		fmt.Printf(usage, version)
	default:
		fmt.Fprintf(os.Stderr, "unknown command %q\n\n", os.Args[1])
		fmt.Fprintf(os.Stderr, usage, version)
		os.Exit(2)
	}
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "error:", err)
		os.Exit(1)
	}
}

func load(path string) (*config.Config, error) {
	if path == "" {
		return nil, errors.New("-config is required")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return config.Load(f, os.Getenv)
}

func runCheck(args []string) error {
	fs := flag.NewFlagSet("check-config", flag.ContinueOnError)
	path := fs.String("config", "", "path to the JSON config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*path)
	if err != nil {
		return err
	}
	fmt.Printf("config ok: %d receivers, listening on %s, auth %s\n",
		len(cfg.Receivers), cfg.Listen, map[bool]string{true: "on", false: "OFF"}[cfg.AuthToken != ""])
	return nil
}

func runTest(args []string) error {
	fs := flag.NewFlagSet("test", flag.ContinueOnError)
	path := fs.String("config", "", "path to the JSON config")
	name := fs.String("receiver", "", "receiver name to send to")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*path)
	if err != nil {
		return err
	}
	for _, r := range cfg.Receivers {
		if r.Name != *name {
			continue
		}
		n, err := notify.New(r, &http.Client{Timeout: 15 * time.Second})
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if err := n.Send(ctx, "✅ alert-chatops-bridge test message"); err != nil {
			return err
		}
		fmt.Printf("test message sent to %s\n", r.Name)
		return nil
	}
	return fmt.Errorf("no receiver named %q in the config", *name)
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	path := fs.String("config", "", "path to the JSON config")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg, err := load(*path)
	if err != nil {
		return err
	}

	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	client := &http.Client{Timeout: 15 * time.Second}
	var routes []server.Route
	for _, r := range cfg.Receivers {
		n, err := notify.New(r, client)
		if err != nil {
			return err
		}
		routes = append(routes, server.Route{Name: r.Name, Notifier: n})
	}
	if cfg.AuthToken == "" {
		log.Warn("authentication is disabled: set auth_token_env, or keep the listener on a trusted network")
	}

	srv := &http.Server{
		Addr: cfg.Listen,
		Handler: server.New(routes, server.Options{
			AuthToken:     cfg.AuthToken,
			MaxAlerts:     cfg.MaxAlertsPerMessage,
			Dedupe:        cfg.DedupeWindow,
			RatePerMinute: cfg.RateLimitPerMinute,
			Log:           log,
		}).Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		_ = srv.Shutdown(sctx)
	}()

	log.Info("listening", "addr", cfg.Listen, "receivers", len(cfg.Receivers), "version", version)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
