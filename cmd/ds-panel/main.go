package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	httpapi "ds-panel/internal/http"
	"ds-panel/internal/install"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func env(key, fallback string) string {
	if value := os.Getenv("DS_" + key); value != "" {
		return value
	}
	return fallback
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "backup":
		return runBackup(ctx, args, stdout)
	case "restore", "restore-resume":
		return runRestore(ctx, command, args, stdout)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var store install.Store
	flags.StringVar(&store.Data, "data", env("DATA_DIR", "data"), "private data root")
	flags.StringVar(&store.KeyFile, "key-file", env("KEY_FILE", "secrets/root.key"), "separate root key file")
	listen := flags.String("listen", env("LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	origin := flags.String("origin", env("ORIGIN", ""), "canonical site origin")
	proxy := flags.String("trusted-proxy", env("TRUSTED_PROXY", ""), "trusted TLS proxy IP or CIDR")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("invalid options")
	}
	switch command {
	case "init", "reissue-code":
		issue := store.Init
		if command == "reissue-code" {
			issue = store.Reissue
		}
		code, err := issue(time.Now())
		if err != nil {
			return fmt.Errorf("%s failed: %w", command, err)
		}
		_, err = fmt.Fprintln(stdout, code)
		return err
	case "migrate":
		return store.Upgrade(ctx, env("DB_USER", ""), env("DB_PASSWORD_FILE", ""))
	case "recover":
		if err := store.Recover(ctx); err != nil {
			return err
		}
		if store.Phase(time.Now()) == install.Consumed {
			fmt.Fprintln(stdout, "DS-I303: transaction rolled back. Run reissue-code locally.")
		} else {
			fmt.Fprintln(stdout, "DS-I304: installation files verified and published.")
		}
		return nil
	case "health":
		_, port, err := net.SplitHostPort(*listen)
		if err != nil {
			return errors.New("invalid listen address")
		}
		client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		res, err := client.Get("http://127.0.0.1:" + port + "/healthz")
		if err != nil {
			return errors.New("HTTP check failed")
		}
		defer res.Body.Close()
		if res.StatusCode != http.StatusOK {
			return errors.New("HTTP check failed")
		}
		return nil
	case "serve":
		ln, err := net.Listen("tcp", *listen)
		if err != nil {
			return errors.New("cannot bind HTTP listener")
		}
		defer ln.Close()
		if *origin == "" {
			host, _, _ := net.SplitHostPort(*listen)
			_, port, _ := net.SplitHostPort(ln.Addr().String())
			*origin = "http://" + net.JoinHostPort(host, port)
		}
		access, err := httpapi.ParseAccess(*origin, *proxy)
		if err != nil {
			return err
		}
		db := install.Database{
			Schema: env("DB_SCHEMA", "ds_panel"), RuntimeUser: env("DB_RUNTIME_USER", ""), RuntimePasswordFile: env("DB_RUNTIME_PASSWORD_FILE", ""),
			Address: env("DB_ADDR", ""), Name: env("DB_NAME", ""), User: env("DB_USER", ""),
			PasswordFile: env("DB_PASSWORD_FILE", ""), TLSName: env("DB_TLS_NAME", ""), CAFile: env("DB_CA_FILE", ""),
		}
		ext := install.ExternalTarget{Address: env("EXTERNAL_DB_ADDR", ""), Host: env("EXTERNAL_DB_HOST", ""), Name: env("EXTERNAL_DB_NAME", "")}
		return serve(ctx, ln, httpapi.New(httpapi.Config{WorkerContext: ctx, DemoTopUp: env("DEMO_TOPUP", "") == "true", Gate: install.NewGate(store), Access: access, Database: db, External: ext}))
	default:
		return errors.New("usage: ds-panel init|reissue-code|recover|migrate|serve|health|backup|restore|restore-resume ...")
	}
}

func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := &http.Server{
		Handler: handler, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second,
		WriteTimeout: 15 * time.Second, IdleTimeout: 45 * time.Second, MaxHeaderBytes: 16 << 10,
		ErrorLog: log.New(io.Discard, "", 0),
	}
	log.Printf("HTTP listening on %s", ln.Addr())
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			srv.Close()
		}
	}()
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return errors.New("HTTP service stopped unexpectedly")
	}
	<-done
	return nil
}
