// Command home-ai is the Home AI gateway: a small Home Assistant add-on that
// asks one AI provider for a category suggestion on behalf of Saldo.
//
// Usage:
//
//	home-ai [serve]     run the gateway (default) and its request page for Home Assistant Ingress
//	home-ai healthcheck exit 0 when the local gateway answers /healthz
//	home-ai version     print the version
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/BertVanBaelen/home-ai/internal/gateway"
)

// version is set at build time: -ldflags "-X main.version=0.1.0".
var version = "0.1.0-dev"

const (
	listenAddr  = ":8099"              // the API Saldo calls, behind the shared secret
	ingressAddr = ":8100"              // the request page, for Home Assistant Ingress only (ingress_port in config.yaml)
	optionsFile = "/data/options.json" // written by Home Assistant
	limitFile   = "/data/limit.json"   // the daily counter
)

func main() {
	cmd := "serve"
	if len(os.Args) > 1 {
		cmd = os.Args[1]
	}
	var err error
	switch cmd {
	case "serve":
		err = serve()
	case "healthcheck":
		err = healthcheck("127.0.0.1" + listenAddr)
	case "version", "--version", "-v":
		fmt.Println(version)
	default:
		fmt.Fprintf(os.Stderr, "usage: home-ai [serve|healthcheck|version]\n")
		os.Exit(2)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "home-ai:", err)
		os.Exit(1)
	}
}

func serve() error {
	ln, err := net.Listen("tcp", listenAddr)
	if err != nil {
		return err
	}
	ingressLn, err := net.Listen("tcp", ingressAddr)
	if err != nil {
		ln.Close()
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	return run(ctx, ln, ingressLn, optionsFile, limitFile, log)
}

// run serves the API on ln and the request page on ingressLn until ctx ends or
// either server fails; then it stops both. Options that are set but wrong (a
// missing key, a plain-http URL off the local network) stop it with an error in
// the log; no provider at all is a valid state: it runs and answers "off".
func run(ctx context.Context, ln, ingressLn net.Listener, optionsPath, limitPath string, log *slog.Logger) error {
	defer ln.Close()
	defer ingressLn.Close()
	cfg, err := gateway.LoadConfig(optionsPath)
	if err != nil {
		return err
	}
	p, err := cfg.Build()
	if err != nil {
		return err
	}
	if p == nil {
		log.Info("home-ai is off: no provider is chosen in the options", "version", version, "addr", ln.Addr().String())
	} else {
		log.Info("home-ai starting", "version", version, "addr", ln.Addr().String(), "provider", p.Name, "model", p.Model,
			"leaves_network", p.LeavesNetwork, "daily_limit", cfg.DailyLimit)
	}
	log.Info("request page", "addr", ingressLn.Addr().String(), "show_requests", cfg.ShowRequests)

	limiter := gateway.NewLimiter(limitPath, cfg.DailyLimit, time.Now)
	requests := gateway.NewLog(gateway.LogSize, cfg.ShowRequests) // shared: the API writes it, the page reads it
	servers := []struct {
		srv *http.Server
		ln  net.Listener
	}{
		// A classify waits up to 60 s for the provider.
		{newServer(gateway.NewHandler(cfg.SharedSecret, p, limiter, log, requests), 90*time.Second, log), ln},
		{newServer(gateway.NewUIHandler(requests, limiter), 10*time.Second, log), ingressLn},
	}
	errc := make(chan error, len(servers))
	for _, s := range servers {
		go func() { errc <- s.srv.Serve(s.ln) }()
	}

	var first error
	pending := len(servers)
	select {
	case first = <-errc: // one server failed: the add-on does not run half
		pending--
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for _, s := range servers {
		if err := s.srv.Shutdown(shutdownCtx); err != nil && first == nil {
			first = err
		}
	}
	for ; pending > 0; pending-- {
		if err := <-errc; err != nil && !errors.Is(err, http.ErrServerClosed) && first == nil {
			first = err
		}
	}
	if first == nil {
		log.Info("stopped")
	}
	return first
}

func newServer(h http.Handler, writeTimeout time.Duration, log *slog.Logger) *http.Server {
	return &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      writeTimeout,
		IdleTimeout:       120 * time.Second,
		ErrorLog:          slog.NewLogLogger(log.Handler(), slog.LevelWarn),
	}
}

// healthcheck is for the Docker HEALTHCHECK: it calls /healthz on addr.
func healthcheck(addr string) error {
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + addr + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz answered %s", resp.Status)
	}
	return nil
}
