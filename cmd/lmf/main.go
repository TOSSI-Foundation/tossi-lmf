// SPDX-FileCopyrightText: 2026 coRAN LABS Private Limited
// SPDX-FileCopyrightText: 2026 TOSSI Foundation
// SPDX-License-Identifier: Apache-2.0

// Command lmf runs the TOSSI Location Management Function.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	tossilog "github.com/TOSSI-Foundation/Tossi-libs/util/logger"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/logger"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/TOSSI-Foundation/tossi-lmf/internal/amf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/config"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/location"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/nrf"
	"github.com/TOSSI-Foundation/tossi-lmf/internal/sbi"
)

func main() {
	cfgPath := flag.String("cfg", "/etc/lmf/lmfcfg.yaml", "configuration file")
	flag.Parse()
	if err := run(*cfgPath); err != nil {
		fmt.Fprintln(os.Stderr, "lmf:", err)
		os.Exit(1)
	}
}

func run(cfgPath string) error {
	cfg, err := config.Load(cfgPath)
	if err != nil {
		return err
	}
	log := newLogger(cfg.Logging.Level)
	version, build := tossilog.BuildInfo()
	log.Info("TossiCore LMF starting", "version", version, "build", build, "nfInstanceId", cfg.NfInstanceID, "lmfId", cfg.LmfID, "apiRoot", cfg.ApiRoot(), "cells", len(cfg.Cells))

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	tlsConfig, err := sbi.ClientTLS(cfg.Sbi.TLS.CA)
	if err != nil {
		return err
	}
	client := sbi.NewClient(tlsConfig)
	nrfClient := nrf.NewClient(cfg, client, log.With("part", "nrf"))
	amfClient := amf.NewClient(client, nrfClient, cfg.NfInstanceID)
	service := location.NewService(cfg, amfClient, log.With("part", "location"))

	mux := http.NewServeMux()
	service.Routes(mux)
	server := sbi.NewServer(cfg.ListenAddress(), sbi.ProblemHandler(mux), log)

	serveErr := make(chan error, 1)
	go func() {
		var err error
		if cfg.Sbi.Scheme == "https" {
			err = server.ListenAndServeTLS(cfg.Sbi.TLS.Pem, cfg.Sbi.TLS.Key)
		} else {
			err = server.ListenAndServe()
		}
		if !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err
		}
		close(serveErr)
	}()

	registered := make(chan struct{})
	go func() {
		nrfClient.Run(ctx)
		close(registered)
	}()

	select {
	case err := <-serveErr:
		stop()
		<-registered
		return fmt.Errorf("SBI server: %w", err)
	case <-ctx.Done():
	}
	log.Info("stopping")
	unsubscribe, cancelUnsubscribe := context.WithTimeout(context.Background(), 3*time.Second)
	service.Unsubscribe(unsubscribe)
	cancelUnsubscribe()
	<-registered // deregisters from the NRF
	// Requests in progress get the grace period. A connection that has sent
	// nothing yet counts as busy for its first 5 s (net/http), so the grace
	// is longer than that; what is still open after it is closed.
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(shutdown); err != nil {
		log.Warn("connections still open at shutdown, closed", "err", err)
		return server.Close()
	}
	return nil
}

func newLogger(level string) *slog.Logger {
	var l slog.Level
	if err := l.UnmarshalText([]byte(level)); err != nil {
		l = slog.LevelInfo
	}
	return logger.New(l) // TossiCore lines, as every TossiCore NF
}
