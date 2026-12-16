package server

import (
	"context"
	_ "embed"
	"errors"
	"fmt"
	"log"
	"net"
	"net/http"
	"sync"
	"time"

	"github.com/andboson/mock-server/internal/services/expectations"
	"github.com/andboson/mock-server/internal/templates"
)

const (
	ServerAddrHTTP    = "SERVER_ADDR_HTTP"
	DefaultServerAddr = ":8081"
)

//go:embed openapi.yaml
var openAPISpec string

type Server struct {
	address string
	server  *http.Server
	store   *expectations.Store

	proxy *proxyConfig // record/proxy mode; nil when PROXY_TARGET is unset

	shutdownCh   chan struct{} // closed by Stop to release pending waits
	shutdownOnce sync.Once

	tpls *templates.Templates
}

// NewServer returns instance of a service and sets up a Server
func NewServer(addr string, tpls *templates.Templates, store *expectations.Store) *Server {
	mux := http.NewServeMux()

	if addr == "" {
		addr = DefaultServerAddr
	}

	s := &Server{
		tpls:       tpls,
		shutdownCh: make(chan struct{}),
		address:    addr,
		store:      store,
		server: &http.Server{
			Handler:           mux,
			ReadHeaderTimeout: 10 * time.Second,
			IdleTimeout:       120 * time.Second,
		},
	}

	mux.HandleFunc("POST /api/expectation", s.AddExpectationHandler)
	mux.HandleFunc("GET /api/expectation/{id}", s.CheckExpectationHandler)
	mux.HandleFunc("PUT /api/expectation/{id}", s.UpdateExpectationHandler)
	mux.HandleFunc("PATCH /api/expectation/{id}", s.PatchExpectationHandler)
	mux.HandleFunc("DELETE /api/expectation/{id}", s.RemoveExpectationHandler)
	mux.HandleFunc("GET /api/expectations", s.GetAllExpectationsHandler)
	mux.HandleFunc("DELETE /api/expectations", s.ClearExpectationsHandler)
	mux.HandleFunc("PUT /api/expectations", s.ReplaceExpectationsHandler)
	mux.HandleFunc("GET /api/history", s.GetHistoryHandler)
	mux.HandleFunc("DELETE /api/history", s.ClearHistoryHandler)
	mux.HandleFunc("GET /expectations-ui", s.ExpectationsUIHandler)
	mux.HandleFunc("GET /openapi.yaml", s.OpenAPISpecHandler)
	mux.HandleFunc("/healthz", s.HealthzHandler)
	mux.Handle("/", s.createHTTPHandler())

	return s
}

// Start starts a httpserver
func (s *Server) Start() error {
	ln, err := net.Listen("tcp", s.address)
	if err != nil {
		return fmt.Errorf("could not listen on %s: %w", s.address, err)
	}

	log.Printf("MOCK Server started: %s", s.address)

	for _, exp := range s.store.DumpAvailableExpectations() {
		log.Println(exp.String())
	}
	if err := s.server.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("can't start Server: %w", err)
	}

	return nil
}

func (s *Server) Stop(ctx context.Context) error {
	s.shutdownOnce.Do(func() { close(s.shutdownCh) }) // release pending waits so they can answer; Shutdown then drains them
	return s.server.Shutdown(ctx)
}

// OpenAPISpecHandler serves the embedded OpenAPI 3.0 specification
func (s *Server) OpenAPISpecHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "application/yaml")
	_, _ = w.Write([]byte(openAPISpec))
}

// HealthzHandler answers liveness probes with 200. It is an explicit route for
// every method, so probe traffic never reaches the mock handler and is not recorded.
func (s *Server) HealthzHandler(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// ExpectationsUIHandler serves the expectations management UI
func (s *Server) ExpectationsUIHandler(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	exps := s.store.DumpAvailableExpectations()

	if err := s.tpls.Tpls.ExecuteTemplate(w, "expectations.tmpl", exps); err != nil {
		http.Error(w, fmt.Sprintf("Template error: %v", err), http.StatusInternalServerError)
		return
	}
}

func (s *Server) createHTTPHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// serve index page
		if r.RequestURI == "/" && r.Method == http.MethodGet {
			w.Header().Add("Content-Type", "text/html; charset=utf-8")
			if err := s.tpls.Tpls.ExecuteTemplate(w, "index.tmpl", s.store.GetHistory(true)); err != nil {
				_, _ = fmt.Fprintf(w, "%+v", err)
			}

			return
		}

		// serve mocks
		s.ServeMocks(w, r)
	})
}
