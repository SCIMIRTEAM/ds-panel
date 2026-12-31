package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"ds-panel/internal/adminpath"
	"ds-panel/internal/domains"
	httpapi "ds-panel/internal/http"
	"ds-panel/internal/install"
	"ds-panel/internal/upgrade"
	"golang.org/x/crypto/acme"
)

var errRestartSelf = errors.New("restart requested")
var newDomainManager = domains.NewManager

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

func envBool(key string) bool {
	v := strings.ToLower(strings.TrimSpace(env(key, "")))
	return v == "true" || v == "1"
}

func run(ctx context.Context, args []string, stdout io.Writer) error {
	command := "serve"
	if len(args) > 0 {
		command, args = args[0], args[1:]
	}
	switch command {
	case "version":
		return runVersion(args, stdout)
	case "upgrade":
		return runUpgrade(ctx, args, stdout)
	case "rollback":
		return runRollback(ctx, args, stdout)
	case "backup":
		return runBackup(ctx, args, stdout)
	case "restore", "restore-resume":
		return runRestore(ctx, command, args, stdout)
	case "admin-path":
		return runAdminPath(ctx, args, stdout)
	}
	flags := flag.NewFlagSet(command, flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	var store install.Store
	flags.StringVar(&store.Data, "data", env("DATA_DIR", "data"), "private data root")
	flags.StringVar(&store.KeyFile, "key-file", env("KEY_FILE", "secrets/root.key"), "separate root key file")
	listen := flags.String("listen", env("LISTEN", "127.0.0.1:8080"), "HTTP listen address")
	origin := flags.String("origin", env("ORIGIN", ""), "canonical site origin")
	proxy := flags.String("trusted-proxy", env("TRUSTED_PROXY", ""), "trusted TLS proxy IP or CIDR")
	tlsMode := flags.String("tls-mode", env("TLS_MODE", "off"), "TLS mode (off or auto)")
	httpListen := flags.String("http-listen", env("HTTP_LISTEN", ":80"), "HTTP listen address in auto-TLS mode")
	httpsListen := flags.String("https-listen", env("HTTPS_LISTEN", ":443"), "HTTPS listen address in auto-TLS mode")
	acmeEmail := flags.String("acme-email", env("ACME_EMAIL", ""), "ACME account email")
	acmeStaging := flags.Bool("acme-staging", envBool("ACME_STAGING"), "use Let's Encrypt staging directory")
	acmeDirectory := flags.String("acme-directory", env("ACME_DIRECTORY", ""), "custom ACME directory URL")
	publicIP := flags.String("public-ip", env("PUBLIC_IP", ""), "comma-separated public IPv4/IPv6 addresses")
	defaultAdminPath := flags.String("admin-path", env("ADMIN_PATH", adminpath.Default), "default admin path for install wizard")
	if err := flags.Parse(args); err != nil || flags.NArg() != 0 {
		return errors.New("invalid options")
	}
	normalizedAdminPath, err := adminpath.Validate(*defaultAdminPath)
	if err != nil {
		return fmt.Errorf("invalid --admin-path: %w", err)
	}
	mode := strings.ToLower(strings.TrimSpace(*tlsMode))
	if mode == "" {
		mode = "off"
	}
	if mode != "off" && mode != "auto" {
		return errors.New("invalid --tls-mode: must be 'off' or 'auto'")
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
		targetAddr := *listen
		if mode == "auto" {
			targetAddr = *httpListen
		}
		_, port, err := net.SplitHostPort(targetAddr)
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
		initialBin, _ := os.Executable()
		if realBin, err := filepath.EvalSymlinks(initialBin); err == nil && realBin != "" {
			initialBin = realBin
		}
		err := runServe(ctx, store, initialBin, mode, *listen, *origin, *proxy, *httpListen, *httpsListen, *acmeEmail, *acmeStaging, *acmeDirectory, *publicIP, normalizedAdminPath)
		if errors.Is(err, errRestartSelf) {
			if initialBin == "" {
				return errors.New("cannot resolve binary path for self-restart")
			}
			return upgrade.ExecSelf(initialBin, os.Args, os.Environ())
		}
		return err
	default:
		return errors.New("usage: ds-panel version|init|reissue-code|recover|migrate|serve|health|backup|restore|restore-resume|upgrade|rollback|admin-path ...")
	}
}

func runServe(ctx context.Context, store install.Store, initialBin, mode, listen, origin, proxy, httpListen, httpsListen, acmeEmail string, acmeStaging bool, acmeDirectory, publicIP, defaultAdminPath string) error {
	db := install.Database{
		Schema: env("DB_SCHEMA", "ds_panel"), RuntimeUser: env("DB_RUNTIME_USER", ""), RuntimePasswordFile: env("DB_RUNTIME_PASSWORD_FILE", ""),
		Address: env("DB_ADDR", ""), Name: env("DB_NAME", ""), User: env("DB_USER", ""),
		PasswordFile: env("DB_PASSWORD_FILE", ""), TLSName: env("DB_TLS_NAME", ""), CAFile: env("DB_CA_FILE", ""),
	}
	ext := install.ExternalTarget{Address: env("EXTERNAL_DB_ADDR", ""), Host: env("EXTERNAL_DB_HOST", ""), Name: env("EXTERNAL_DB_NAME", "")}
	domCfg := domains.Config{
		TLSMode:            mode,
		HTTPListen:         httpListen,
		HTTPSListen:        httpsListen,
		DefaultACMEEmail:   acmeEmail,
		DefaultACMEStaging: acmeStaging,
		ACMEDirectory:      acmeDirectory,
		PublicIPs:          domains.ParsePublicIPs(publicIP),
	}

	restartCh, stopRestart := notifyRestartSignal()
	defer stopRestart()
	serveCtx, cancelServe := context.WithCancel(ctx)
	defer cancelServe()
	var restarting atomic.Bool
	go func() {
		select {
		case <-restartCh:
			restarting.Store(true)
			cancelServe()
		case <-serveCtx.Done():
		}
	}()

	workDir, _ := os.Getwd()
	launchArgs := buildServeLaunchArgs(store, listenAddr{listen, httpListen, httpsListen}, tlsLaunchOpts{
		Mode: mode, Origin: origin, Proxy: proxy, Email: acmeEmail,
		Staging: acmeStaging, Directory: acmeDirectory, PublicIP: publicIP,
	})

	recordServerMeta := func(readyzURL string) *upgrade.Manager {
		upgCfg := upgrade.ConfigFromEnv(store, readyzURL, os.Args[1:])
		if initialBin != "" {
			upgCfg.BinaryPath = initialBin
		}
		upgCfg.ServerLaunchArgs = launchArgs
		upgCfg.ServerWorkDir = workDir
		mgr := upgrade.NewManager(upgCfg)
		if store.Installed() {
			_ = upgrade.WriteServerMeta(store.Data, upgrade.ServerMeta{
				PID:        os.Getpid(),
				BinaryPath: upgCfg.BinaryPath,
				Args:       os.Args[1:],
				LaunchArgs: launchArgs,
				WorkDir:    workDir,
				ReadyzURL:  readyzURL,
				DeployMode: mgr.DetectDeployMode(),
			})
		}
		return mgr
	}

	if mode == "auto" {
		httpLn, err := net.Listen("tcp", httpListen)
		if err != nil {
			return bindError("HTTP", httpListen, err)
		}
		defer httpLn.Close()
		httpsLn, err := net.Listen("tcp", httpsListen)
		if err != nil {
			return bindError("HTTPS", httpsListen, err)
		}
		defer httpsLn.Close()

		if strings.HasSuffix(httpListen, ":0") {
			domCfg.HTTPListen = httpLn.Addr().String()
		}
		if strings.HasSuffix(httpsListen, ":0") {
			domCfg.HTTPSListen = httpsLn.Addr().String()
		}
		_, httpPort, _ := net.SplitHostPort(httpLn.Addr().String())
		readyzURL := "http://127.0.0.1:" + httpPort + "/readyz"
		if origin == "" {
			host, _, _ := net.SplitHostPort(httpListen)
			if host == "" || host == "0.0.0.0" || host == "::" {
				host = "127.0.0.1"
			}
			origin = "http://" + net.JoinHostPort(host, httpPort)
		}
		access, err := httpapi.ParseAccessWithMode(origin, proxy, true)
		if err != nil {
			return err
		}
		domainMgr := newDomainManager(domCfg)
		upgMgr := recordServerMeta(readyzURL)
		handler := httpapi.New(httpapi.Config{
			WorkerContext:    serveCtx,
			DemoTopUp:        env("DEMO_TOPUP", "") == "true",
			DefaultAdminPath: defaultAdminPath,
			Gate:             install.NewGate(store),
			Access:           access,
			Database:         db,
			External:         ext,
			Domains:          domainMgr,
			Upgrade:          upgMgr,
		})
		tlsCfg := &tls.Config{
			MinVersion:     tls.VersionTLS12,
			GetCertificate: domainMgr.GetCertificate,
			NextProtos:     []string{"h2", "http/1.1", acme.ALPNProto},
		}
		err = serveAutoTLS(serveCtx, httpLn, httpsLn, tlsCfg, handler)
		if restarting.Load() && err == nil {
			return errRestartSelf
		}
		if !restarting.Load() {
			upgrade.RemoveServerMeta(store.Data, os.Getpid())
		}
		return err
	}

	ln, err := net.Listen("tcp", listen)
	if err != nil {
		return errors.New("cannot bind HTTP listener")
	}
	defer ln.Close()
	_, port, _ := net.SplitHostPort(ln.Addr().String())
	readyzURL := "http://127.0.0.1:" + port + "/readyz"
	if origin == "" {
		host, _, _ := net.SplitHostPort(listen)
		if host == "" || host == "0.0.0.0" || host == "::" {
			host = "127.0.0.1"
		}
		origin = "http://" + net.JoinHostPort(host, port)
	}
	access, err := httpapi.ParseAccess(origin, proxy)
	if err != nil {
		return err
	}
	domainMgr := newDomainManager(domCfg)
	upgMgr := recordServerMeta(readyzURL)
	err = serve(serveCtx, ln, httpapi.New(httpapi.Config{
		WorkerContext:    serveCtx,
		DemoTopUp:        env("DEMO_TOPUP", "") == "true",
		DefaultAdminPath: defaultAdminPath,
		Gate:             install.NewGate(store),
		Access:           access,
		Database:         db,
		External:         ext,
		Domains:          domainMgr,
		Upgrade:          upgMgr,
	}))
	if restarting.Load() && err == nil {
		return errRestartSelf
	}
	if !restarting.Load() {
		upgrade.RemoveServerMeta(store.Data, os.Getpid())
	}
	return err
}

type listenAddr struct {
	Listen      string
	HTTPListen  string
	HTTPSListen string
}

type tlsLaunchOpts struct {
	Mode      string
	Origin    string
	Proxy     string
	Email     string
	Staging   bool
	Directory string
	PublicIP  string
}

// buildServeLaunchArgs builds explicit, non-sensitive serve arguments so a helper
// process can relaunch the service even when its configuration came from env vars
// and the helper has a different environment. Database credentials are never included.
func buildServeLaunchArgs(store install.Store, ln listenAddr, tlsOpts tlsLaunchOpts) []string {
	absOrClean := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	args := []string{
		"serve",
		"--data", absOrClean(store.Data),
		"--key-file", absOrClean(store.KeyFile),
		"--listen", ln.Listen,
		"--tls-mode", tlsOpts.Mode,
		"--http-listen", ln.HTTPListen,
		"--https-listen", ln.HTTPSListen,
	}
	if tlsOpts.Origin != "" {
		args = append(args, "--origin", tlsOpts.Origin)
	}
	if tlsOpts.Proxy != "" {
		args = append(args, "--trusted-proxy", tlsOpts.Proxy)
	}
	if tlsOpts.Email != "" {
		args = append(args, "--acme-email", tlsOpts.Email)
	}
	if tlsOpts.Staging {
		args = append(args, "--acme-staging")
	}
	if tlsOpts.Directory != "" {
		args = append(args, "--acme-directory", tlsOpts.Directory)
	}
	if tlsOpts.PublicIP != "" {
		args = append(args, "--public-ip", tlsOpts.PublicIP)
	}
	return args
}

func isPermissionError(err error) bool {
	if errors.Is(err, os.ErrPermission) || errors.Is(err, syscall.EACCES) {
		return true
	}
	var errno syscall.Errno
	if errors.As(err, &errno) && errno == 10013 { // WSAEACCES on Windows
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "permission denied") ||
		strings.Contains(msg, "access is denied") ||
		strings.Contains(msg, "forbidden by its access permissions")
}

func bindError(kind, addr string, err error) error {
	if isPermissionError(err) {
		return fmt.Errorf("无法监听 %s %s，请授予低端口权限。permission denied (binding privileged ports 80/443 requires Linux CAP_NET_BIND_SERVICE/root, Windows Administrator privileges, or custom non-privileged ports via --http-listen/--https-listen)", kind, addr)
	}
	return fmt.Errorf("无法监听 %s %s，请检查端口是否已被占用。%w", kind, addr, err)
}

func newHTTPServer(handler http.Handler, tlsCfg *tls.Config) *http.Server {
	return &http.Server{
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      60 * time.Second,
		IdleTimeout:       45 * time.Second,
		MaxHeaderBytes:    16 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
}

func serve(ctx context.Context, ln net.Listener, handler http.Handler) error {
	srv := newHTTPServer(handler, nil)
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

func serveAutoTLS(ctx context.Context, httpLn, httpsLn net.Listener, tlsCfg *tls.Config, handler http.Handler) error {
	httpSrv := newHTTPServer(handler, nil)
	httpsSrv := newHTTPServer(handler, tlsCfg)

	log.Printf("HTTP listening on %s (auto-TLS mode)", httpLn.Addr())
	log.Printf("HTTPS listening on %s (auto-TLS mode)", httpsLn.Addr())

	srvCtx, cancel := context.WithCancel(ctx)
	defer cancel()

	errCh := make(chan error, 2)
	go func() {
		if err := httpSrv.Serve(httpLn); !errors.Is(err, http.ErrServerClosed) {
			errCh <- errors.New("HTTP service stopped unexpectedly")
			cancel()
			return
		}
		errCh <- nil
	}()
	go func() {
		if err := httpsSrv.ServeTLS(httpsLn, "", ""); !errors.Is(err, http.ErrServerClosed) {
			errCh <- errors.New("HTTPS service stopped unexpectedly")
			cancel()
			return
		}
		errCh <- nil
	}()

	<-srvCtx.Done()
	shutdown, sCancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer sCancel()
	if err := httpSrv.Shutdown(shutdown); err != nil {
		httpSrv.Close()
	}
	if err := httpsSrv.Shutdown(shutdown); err != nil {
		httpsSrv.Close()
	}

	e1, e2 := <-errCh, <-errCh
	if e1 != nil {
		return e1
	}
	return e2
}
