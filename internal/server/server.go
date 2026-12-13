// Package server wires the hub to two listeners: the public port (MCP and OAuth; tunnel
// this one) and the private owner port.
package server

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/progamesigner/ravens-rest/internal/events"
	"github.com/progamesigner/ravens-rest/internal/hub"
	"github.com/progamesigner/ravens-rest/internal/mcp"
	"github.com/progamesigner/ravens-rest/internal/oauth"
	"github.com/progamesigner/ravens-rest/internal/owner"
	"github.com/progamesigner/ravens-rest/internal/store"
	"github.com/progamesigner/ravens-rest/internal/wake"
)

type Config struct {
	DataDir    string
	PublicAddr string // MCP and OAuth
	OwnerAddr  string
	PublicURL  string // OAuth issuer; empty: taken from each request
	OwnerToken string // empty: read or created in DataDir
	// AllowInsecure permits http and private addresses for callbacks and client metadata. Tests only.
	AllowInsecure bool
	Wake          wake.Options
	EventsBackoff func(n int) time.Duration
	Log           *slog.Logger
}

type Server struct {
	Hub        *hub.Hub
	Events     *events.Events
	Waker      *wake.Waker
	OAuth      *oauth.Server
	OwnerToken string
	PublicURL  string // where the public listener is, e.g. http://127.0.0.1:7841
	OwnerURL   string
	store      *store.Store
	lock       *os.File
	public     *http.Server
	owner      *http.Server
}

// OwnerToken reads the owner token from dataDir, creating it on first use.
func OwnerToken(dataDir string) (string, error) {
	path := filepath.Join(dataDir, "owner-token")
	if raw, err := os.ReadFile(path); err == nil {
		return strings.TrimSpace(string(raw)), nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return "", err
	}
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return "", err
	}
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	token := "ro_" + base64.RawURLEncoding.EncodeToString(b)
	return token, os.WriteFile(path, []byte(token+"\n"), 0o600)
}

func Start(ctx context.Context, cfg Config) (*Server, error) {
	if cfg.Log == nil {
		cfg.Log = slog.Default()
	}
	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return nil, err
	}
	lock, err := store.LockDataDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	started := false
	defer func() {
		if !started {
			_ = lock.Close()
		}
	}()
	if cfg.OwnerToken == "" {
		t, err := OwnerToken(cfg.DataDir)
		if err != nil {
			return nil, err
		}
		cfg.OwnerToken = t
	}
	st, err := store.Open(ctx, filepath.Join(cfg.DataDir, "ravens.db"))
	if err != nil {
		return nil, err
	}
	h, err := hub.New(ctx, st, cfg.Log)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	s := &Server{Hub: h, store: st, lock: lock, OwnerToken: cfg.OwnerToken}
	s.Events = events.New(h, st.DB(), cfg.Log, events.Options{AllowInsecure: cfg.AllowInsecure, Backoff: cfg.EventsBackoff})
	cfg.Wake.AllowInsecure = cfg.AllowInsecure
	s.Waker = wake.New(h, cfg.Log, cfg.Wake)
	s.OAuth = oauth.New(h, st.DB(), cfg.Log, oauth.Config{Issuer: cfg.PublicURL, OwnerToken: cfg.OwnerToken, AllowInsecure: cfg.AllowInsecure})

	pub := http.NewServeMux()
	handler := &mcp.Handler{Hub: h, Events: s.Events, OAuth: s.OAuth, Log: cfg.Log}
	pub.Handle("/mcp", handler)
	pub.Handle("/mcp/{token}", handler)
	pub.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("ok")) })
	s.OAuth.Routes(pub)

	own := http.NewServeMux()
	(&owner.API{Hub: h, Events: s.Events, OAuth: s.OAuth, Token: cfg.OwnerToken, Log: cfg.Log}).Routes(own)

	pl, err := net.Listen("tcp", cfg.PublicAddr)
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	ol, err := net.Listen("tcp", cfg.OwnerAddr)
	if err != nil {
		_ = pl.Close()
		_ = st.Close()
		return nil, err
	}
	s.PublicURL, s.OwnerURL = "http://"+pl.Addr().String(), "http://"+ol.Addr().String()
	s.public = &http.Server{Handler: pub, ReadHeaderTimeout: 10 * time.Second}
	s.owner = &http.Server{Handler: own, ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.public.Serve(pl) }()
	go func() { _ = s.owner.Serve(ol) }()
	started = true
	return s, nil
}

// DB is the hub's database, for inspection.
func (s *Server) DB() *sql.DB { return s.store.DB() }

// Close stops listening, lets deliveries and wakes finish, then closes the database.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = s.public.Shutdown(ctx)
	_ = s.owner.Shutdown(ctx)
	s.Waker.Stop()
	s.Events.Settle()
	err := s.store.Close()
	_ = s.lock.Close()
	return err
}
