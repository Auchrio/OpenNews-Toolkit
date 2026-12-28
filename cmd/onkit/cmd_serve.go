package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Auchrio/opennews-toolkit/internal/envelope"
	"github.com/Auchrio/opennews-toolkit/internal/server"
	"github.com/Auchrio/opennews-toolkit/internal/source"
)

func newServeCmd() *cobra.Command {
	var cfg server.Config
	var addr, mode, tlsCert, tlsKey string
	cmd := &cobra.Command{
		Use:   "serve [dir]",
		Short: "Host an OpenNews source over HTTP",
		Long: `Host an OpenNews source over HTTP in one of three modes:

  plain      serve files as-is
  encrypted  serve a pre-encrypted store produced by 'onkit encrypt'
  proxy      encrypt plaintext files on the fly (passphrase required)

If [dir] contains a manifest.json it is hosted as a single source. Otherwise
every immediate subdirectory that contains a manifest.json is hosted as its
own source under /<subdir>/ (for example /daily/manifest.json), and "/"
returns a JSON index of the hosted sources.`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			c := readCLI(cmd)
			paths, err := source.ResolvePaths(dirArg(args), c.manifestFlag)
			if err != nil {
				return err
			}
			modeVal := strings.ToLower(strings.TrimSpace(mode))
			switch modeVal {
			case "plain", "encrypted", "proxy":
			default:
				return fmt.Errorf("invalid --mode %q (expected plain, encrypted, or proxy)", mode)
			}
			if (tlsCert == "") != (tlsKey == "") {
				return fmt.Errorf("--tls-cert and --tls-key must be specified together")
			}
			if modeVal != "proxy" {
				if cfg.EncryptManifest {
					c.warnf("--encrypt-manifest only applies to proxy mode")
				}
				if cfg.AllowPlaintext {
					c.warnf("--allow-plaintext only applies to proxy mode")
				}
				if cfg.NoCache {
					c.warnf("--no-cache only applies to proxy mode")
				}
			}

			sourceNames, multi, err := server.DiscoverSources(paths.Root)
			if err != nil {
				return err
			}
			hubManifest := false
			if multi {
				if info, statErr := os.Stat(filepath.Join(paths.Root, "manifest.json")); statErr == nil && !info.IsDir() {
					hubManifest = true
				}
			}
			var keySources []string
			if multi {
				keySources = sourceNames
			}
			requireKey := modeVal == "proxy" || (modeVal == "encrypted" && cfg.VerifyKey)
			pass, perSource, err := c.resolveKeys(keySources, requireKey)
			if err != nil {
				return err
			}

			manifestEncrypted := false
			if !multi {
				if data, rerr := os.ReadFile(paths.ManifestPath); rerr == nil {
					manifestEncrypted = envelope.IsEnvelope(data)
				}
			}
			if modeVal == "proxy" && cfg.EncryptManifest {
				manifestEncrypted = true
			}

			cfg.Root = paths.Root
			cfg.Mode = server.Mode(modeVal)
			cfg.Passphrase = pass
			cfg.Passphrases = perSource
			cfg.LogWriter = c.stderr
			srv, err := server.New(cfg)
			if err != nil {
				return err
			}

			ln, err := net.Listen("tcp", addr)
			if err != nil {
				return fmt.Errorf("listen %s: %w", addr, err)
			}

			httpSrv := &http.Server{
				Addr:              addr,
				Handler:           srv.Handler(),
				ReadHeaderTimeout: 10 * time.Second,
				ReadTimeout:       30 * time.Second,
				WriteTimeout:      60 * time.Second,
				IdleTimeout:       120 * time.Second,
			}

			ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
			defer stop()

			errCh := make(chan error, 1)
			go func() {
				var serveErr error
				if tlsCert != "" {
					serveErr = httpSrv.ServeTLS(ln, tlsCert, tlsKey)
				} else {
					serveErr = httpSrv.Serve(ln)
				}
				if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
					errCh <- serveErr
					return
				}
				errCh <- nil
			}()

			scheme := "http"
			if tlsCert != "" {
				scheme = "https"
			}
			if multi {
				startup := map[string]any{
					"root":        paths.Root,
					"mode":        modeVal,
					"addr":        ln.Addr().String(),
					"url":         fmt.Sprintf("%s://%s", scheme, ln.Addr().String()),
					"tls":         tlsCert != "",
					"multiSource": true,
					"hubManifest": hubManifest,
					"sources":     sourceNames,
				}
				if hubManifest {
					startup["manifest"] = "/manifest.json"
				}
				if modeVal == "proxy" {
					startup["manifestEncrypted"] = cfg.EncryptManifest
				}
				if c.jsonOut {
					_ = c.printJSON(startup)
				} else {
					c.printf("Serving %d source(s) under %s in %s mode at %s://%s\n", len(sourceNames), paths.Root, modeVal, scheme, ln.Addr().String())
					if hubManifest {
						c.printf("  %s://%s/manifest.json (hub)\n", scheme, ln.Addr().String())
					}
					for _, name := range sourceNames {
						manifestPath := (&url.URL{Path: "/" + name + "/manifest.json"}).EscapedPath()
						c.printf("  %s://%s%s\n", scheme, ln.Addr().String(), manifestPath)
					}
				}
			} else {
				startup := map[string]any{
					"root":              paths.Root,
					"mode":              modeVal,
					"addr":              ln.Addr().String(),
					"url":               fmt.Sprintf("%s://%s", scheme, ln.Addr().String()),
					"manifestEncrypted": manifestEncrypted,
					"tls":               tlsCert != "",
				}
				if c.jsonOut {
					_ = c.printJSON(startup)
				} else {
					c.printf("Serving %s in %s mode at %s://%s (manifest encrypted: %v)\n", paths.Root, modeVal, scheme, ln.Addr().String(), manifestEncrypted)
				}
			}

			select {
			case <-ctx.Done():
				c.vlogf("shutting down")
				shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = httpSrv.Shutdown(shutdownCtx)
				<-errCh
				return nil
			case serveErr := <-errCh:
				return serveErr
			}
		},
	}
	f := cmd.Flags()
	f.StringVar(&mode, "mode", "plain", "hosting mode: plain, encrypted, or proxy")
	f.StringVar(&addr, "addr", ":8080", "listen address")
	f.BoolVar(&cfg.EncryptManifest, "encrypt-manifest", false, "proxy mode: encrypt manifest.json responses")
	f.BoolVar(&cfg.AllowPlaintext, "allow-plaintext", false, "proxy mode: serve plaintext paths (debugging only)")
	f.StringVar(&cfg.CORSOrigin, "cors-origin", "*", "Access-Control-Allow-Origin value")
	f.BoolVar(&cfg.NoCache, "no-cache", false, "proxy mode: disable the envelope cache (fresh salt/IV per response)")
	f.Int64Var(&cfg.MaxFileSize, "max-file-size", 32<<20, "maximum file size in bytes to read and encrypt")
	f.BoolVar(&cfg.EncryptRemote, "encrypt-remote", false, "proxy mode: rewrite remote image URLs to .encrypted")
	f.BoolVar(&cfg.VerifyKey, "verify-key", false, "encrypted mode: verify the passphrase at startup")
	f.BoolVar(&cfg.AccessLog, "access-log", false, "log requests (paths only, never query strings)")
	f.StringVar(&tlsCert, "tls-cert", "", "TLS certificate file")
	f.StringVar(&tlsKey, "tls-key", "", "TLS private key file")
	return cmd
}
