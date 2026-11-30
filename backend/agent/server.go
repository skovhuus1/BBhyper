package agent

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

func ServerTLS(authority []byte) (*tls.Config, error) {
	trust := x509.NewCertPool()
	if !trust.AppendCertsFromPEM(authority) {
		return nil, errors.New("agent requires its controller trust certificate")
	}
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ClientAuth: tls.RequireAndVerifyClientCert,
		ClientCAs:  trust,
	}, nil
}

func Handler(token string, inventory func(context.Context) (Snapshot, error)) (http.Handler, error) {
	if !ValidToken(token) {
		return nil, errors.New("agent requires a 32-byte base64url token")
	}
	tokenDigest := sha256.Sum256([]byte(token))
	mux := http.NewServeMux()
	// Limit concurrent native reads even if the manager is restarted or has several replicas.
	slots := make(chan struct{}, 2)
	mux.HandleFunc("GET /v1/inventory", func(w http.ResponseWriter, r *http.Request) {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		default:
			http.Error(w, "Agent busy", http.StatusServiceUnavailable)
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 9*time.Second)
		defer cancel()
		result, err := inventory(ctx)
		if err != nil || result.Validate() != nil {
			http.Error(w, "Host inventory unavailable", http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(result)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		provided, found := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
		providedDigest := sha256.Sum256([]byte(provided))
		if !found || len(r.Header.Values("Authorization")) != 1 || subtle.ConstantTimeCompare(providedDigest[:], tokenDigest[:]) != 1 {
			w.Header().Set("WWW-Authenticate", "Bearer")
			http.Error(w, "Unauthorized", http.StatusUnauthorized)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}
