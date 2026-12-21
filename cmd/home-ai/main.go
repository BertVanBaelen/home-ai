// Command home-ai is the Home AI gateway: a small Home Assistant add-on that
// asks one AI provider to pick one option from a list on behalf of its clients.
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
	"strings"
	"syscall"
	"time"

	"github.com/BertVanBaelen/home-ai/internal/gateway"
)

// version is set at build time: -ldflags "-X main.version=0.1.0".
var version = "0.1.0-dev"

const (
	listenPort = "8099" // fixed: the page and the log say so, a client adds it to the hostname itself

	defaultAPIAddr     = ":" + listenPort     // the API the clients call, each behind its own secret
	defaultIngressAddr = ":8100"              // the request page, for Home Assistant Ingress only (ingress_port in config.yaml)
	defaultOptionsFile = "/data/options.json" // written by Home Assistant
	defaultLimitFile   = "/data/limit.json"   // the daily counter of each client
)

// settings is where the gateway listens and which files it reads and writes. Home Assistant sets none
// of the HOME_AI_* variables, so in the add-on every value is its default above; a developer sets them
// to run the gateway on a PC. The log and the page keep saying port 8099, the port a client dials.
type settings struct{ api, ingress, options, limit string }

func settingsFrom(getenv func(string) string) settings {
	pick := func(name, def string) string {
		if v := strings.TrimSpace(getenv(name)); v != "" {
			return v
		}
		return def
	}
	return settings{
		api:     pick("HOME_AI_ADDR", defaultAPIAddr),
		ingress: pick("HOME_AI_INGRESS_ADDR", defaultIngressAddr),
		options: pick("HOME_AI_OPTIONS_FILE", defaultOptionsFile),
		limit:   pick("HOME_AI_LIMIT_FILE", defaultLimitFile),
	}
}

// healthTarget is the loopback address of the API: the same port, whatever host it is bound to.
func healthTarget(api string) (string, error) {
	_, port, err := net.SplitHostPort(api)
	if err != nil {
		return "", err
	}
	return net.JoinHostPort("127.0.0.1", port), nil
}

// shutdownGrace is how long a stop waits for requests that are still running. A choose call can wait
// up to 60 s for the provider, so a stop in the middle of one is cut off after this; a test shortens it.
var shutdownGrace = 10 * time.Second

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
		var target string
		if target, err = healthTarget(settingsFrom(os.Getenv).api); err == nil {
			err = healthcheck(target)
		}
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
	st := settingsFrom(os.Getenv)
	ln, err := net.Listen("tcp", st.api)
	if err != nil {
		return err
	}
	ingressLn, err := net.Listen("tcp", st.ingress)
	if err != nil {
		ln.Close()
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log := slog.New(slog.NewJSONHandler(os.Stdout, nil))
	slog.SetDefault(log)
	return run(ctx, ln, ingressLn, st.options, st.limit, log)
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
			"leaves_network", p.LeavesNetwork, "clients", len(cfg.Clients))
		if len(cfg.Clients) == 0 {
			log.Warn("no clients are configured: nobody can call the gateway")
		}
	}
	specs := make([]gateway.LogSpec, len(cfg.Clients))
	for i, c := range cfg.Clients {
		specs[i] = gateway.LogSpec{Name: c.Name, ShowText: c.ShowRequests}
		log.Info("client", "name", c.Name, "profile", c.Profile, "daily_limit", c.DailyLimit, "show_requests", c.ShowRequests)
	}
	log.Info("request page", "addr", ingressLn.Addr().String())
	// Computed once: the request page shows it at the top and the log says it here, so the
	// installer knows what to enter as the host in a client add-on.
	address := ownAddress(os.Hostname)
	if address == "" {
		log.Warn("clients reach this add-on at an address that is not known: the hostname cannot be read")
	} else {
		log.Info("clients reach this add-on at", "address", address, "port", listenPort)
	}

	limiter := gateway.NewLimiter(limitPath, time.Now)
	requests := gateway.NewLogs(gateway.LogSize, specs) // shared: the API writes them, the page reads them
	servers := []struct {
		srv *http.Server
		ln  net.Listener
	}{
		// A choose call waits up to 60 s for the provider.
		{newServer(gateway.NewHandler(cfg.Clients, p, limiter, log, requests), 90*time.Second, log), ln},
		{newServer(gateway.NewUIHandler(requests, limiter, cfg.Clients, address), 10*time.Second, log), ingressLn},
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
	shutdownCtx, cancel := context.WithTimeout(context.Background(), shutdownGrace)
	defer cancel()
	for _, s := range servers {
		err := s.srv.Shutdown(shutdownCtx)
		if errors.Is(err, context.DeadlineExceeded) {
			// A call to the provider (up to 60 s) outlived the grace period: a normal stop, the call is cut off.
			log.Warn("a request was still running when the add-on stopped and was cut off")
			s.srv.Close()
			err = nil
		}
		if err != nil && first == nil {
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

// ownAddress is where the clients reach this add-on: the hostname the container
// reports for itself, without the port (a client adds the fixed API port itself).
// It is "" when the hostname cannot be read.
// UNVERIFIED: that the hostname equals the name other add-ons resolve on the real
// server; the owner checks it there.
func ownAddress(hostname func() (string, error)) string {
	h, err := hostname()
	if err != nil {
		return ""
	}
	return h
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
