package main

import (
	"context"
	"crypto/tls"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/nodejoin"
)

type managedHandler func(string, *tls.Config) (http.Handler, *tls.Config, error)

func serveManagedAgent(ctx context.Context, stateDir string, log *slog.Logger, handler managedHandler) {
	dir := filepath.Join(stateDir, nodejoin.ListenerDirName)
	retry := time.NewTicker(5 * time.Second)
	defer retry.Stop()
	var reported bool
	for ctx.Err() == nil {
		binding, err := nodejoin.ReadListener(dir)
		if err == nil {
			err = listenForManagement(ctx, binding, log, handler)
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) && ctx.Err() == nil && !reported {
			log.Warn("managed host listener is not ready", "error", err.Error())
			reported = true
		}
		select {
		case <-ctx.Done():
			return
		case <-retry.C:
		}
	}
}

func listenForManagement(ctx context.Context, binding nodejoin.Listener, log *slog.Logger, handler managedHandler) error {
	tlsConfig, err := agent.ServerTLS(binding.Authority)
	if err != nil {
		return err
	}
	mux, config, err := handler(binding.Token, tlsConfig)
	if err != nil {
		return err
	}
	config.Certificates = []tls.Certificate{binding.Certificate}
	var sockets net.ListenConfig
	listener, err := sockets.Listen(ctx, "tcp4", binding.Bind)
	if err != nil {
		return err
	}
	defer listener.Close()
	srv := &http.Server{Handler: mux, TLSConfig: config, ReadHeaderTimeout: 4 * time.Second, ReadTimeout: 6 * time.Second,
		WriteTimeout: 36 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16 << 10}
	done := make(chan error, 1)
	go func() { done <- srv.ServeTLS(listener, "", "") }()
	log.Info("BBHyper managed host listener ready", "address", binding.Bind)
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdown, cancel := context.WithTimeout(context.Background(), 6*time.Second)
		defer cancel()
		return srv.Shutdown(shutdown)
	}
}
