package main

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"rinse/engine"
)

//go:embed ui
var uiFiles embed.FS

type job struct {
	Running  bool   `json:"running"`
	Done     int    `json:"done"`
	Total    int    `json:"total"`
	Label    string `json:"label"`
	Finished string `json:"finished,omitempty"`
	Error    string `json:"error,omitempty"`
	Result   any    `json:"result,omitempty"`
	cancel   context.CancelFunc
}

type server struct {
	eng      *engine.Engine
	token    string
	port     int
	mu       sync.Mutex
	jobs     map[string]*job
	lastSeen atomic.Int64
	onReady  func()
	ready    sync.Once
}

func newServer(e *engine.Engine) *server {
	b := make([]byte, 24)
	rand.Read(b)
	s := &server{eng: e, token: hex.EncodeToString(b), jobs: map[string]*job{}}
	s.lastSeen.Store(time.Now().Unix())
	return s
}

func (s *server) url() string { return fmt.Sprintf("http://localhost:%d/?t=%s", s.port, s.token) }

func (s *server) listen(port int) error {
	l, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	s.port = l.Addr().(*net.TCPAddr).Port
	go http.Serve(l, s.handler())
	return nil
}

func (s *server) okToken(t string) bool {
	return subtle.ConstantTimeCompare([]byte(t), []byte(s.token)) == 1
}

// handler answers only to this launch's token and only on a loopback host name,
// so other web pages (including ones using DNS rebinding) cannot drive it.
func (s *server) handler() http.Handler {
	static, _ := fs.Sub(uiFiles, "ui")
	files := http.FileServerFS(static)
	api := s.routes()
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, _ := net.SplitHostPort(r.Host)
		if host != "localhost" && host != "127.0.0.1" {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; frame-ancestors 'none'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-store")
		if strings.HasPrefix(r.URL.Path, "/api/") {
			if !s.okToken(r.Header.Get("X-Rinse-Token")) {
				http.Error(w, "forbidden", http.StatusForbidden)
				return
			}
			s.lastSeen.Store(time.Now().Unix())
			r.Body = http.MaxBytesReader(w, r.Body, 8<<20)
			api.ServeHTTP(w, r)
			return
		}
		files.ServeHTTP(w, r)
	})
}

func reply(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		v = map[string]string{"error": err.Error()}
	}
	json.NewEncoder(w).Encode(v)
}

func (s *server) start(kind string, run func(ctx context.Context, progress func(int, int, string)) (any, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if j := s.jobs[kind]; j != nil && j.Running {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	j := &job{Running: true, cancel: cancel}
	s.jobs[kind] = j
	go func() {
		defer cancel()
		res, err := run(ctx, func(d, t int, l string) {
			s.mu.Lock()
			j.Done, j.Total, j.Label = d, t, l
			s.mu.Unlock()
		})
		s.mu.Lock()
		defer s.mu.Unlock()
		j.Running, j.Finished = false, time.Now().Format(time.RFC3339)
		if err != nil {
			j.Error = err.Error()
			return
		}
		j.Result = res
	}()
}

func (s *server) routes() http.Handler {
	m := http.NewServeMux()
	e := s.eng
	ok := map[string]bool{"ok": true}
	body := func(r *http.Request, v any) error { return json.NewDecoder(r.Body).Decode(v) }

	m.HandleFunc("GET /api/state", func(w http.ResponseWriter, r *http.Request) {
		s.ready.Do(func() {
			if s.onReady != nil {
				s.onReady()
			}
		})
		reply(w, map[string]any{"disk": e.DiskSpace(), "held": e.Batches(), "home": e.Home, "fullAccess": e.FullDiskAccess(), "version": version}, nil)
	})
	m.HandleFunc("POST /api/scan/{kind}", func(w http.ResponseWriter, r *http.Request) {
		kind := r.PathValue("kind")
		switch kind {
		case "junk":
			s.start(kind, func(_ context.Context, p func(int, int, string)) (any, error) { return e.Junk(p), nil })
		case "files":
			s.start(kind, func(c context.Context, p func(int, int, string)) (any, error) {
				idx, err := e.Index(c, p)
				if err != nil {
					return nil, err
				}
				return idx, nil
			})
		case "apps":
			s.start(kind, func(_ context.Context, p func(int, int, string)) (any, error) { return e.Apps(p), nil })
		case "startup":
			s.start(kind, func(_ context.Context, p func(int, int, string)) (any, error) { return e.StartupItems(), nil })
		default:
			http.NotFound(w, r)
			return
		}
		reply(w, ok, nil)
	})
	m.HandleFunc("POST /api/cancel/{kind}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		if j := s.jobs[r.PathValue("kind")]; j != nil {
			j.cancel()
		}
		s.mu.Unlock()
		reply(w, ok, nil)
	})
	m.HandleFunc("GET /api/job/{kind}", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		var j job
		if p := s.jobs[r.PathValue("kind")]; p != nil {
			j = *p
		}
		s.mu.Unlock()
		reply(w, j, nil)
	})
	m.HandleFunc("GET /api/map", func(w http.ResponseWriter, r *http.Request) {
		v, err := e.Map(r.URL.Query().Get("path"))
		reply(w, v, err)
	})
	m.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) { reply(w, e.Health(), nil) })
	m.HandleFunc("POST /api/remove", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			IDs []string `json:"ids"`
			Now bool     `json:"now"`
		}
		if err := body(r, &q); err != nil {
			reply(w, nil, err)
			return
		}
		v, err := e.Remove(q.IDs, q.Now)
		reply(w, v, err)
	})
	batch := func(f func(id string) (any, error)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			var q struct{ ID string }
			if err := body(r, &q); err != nil {
				reply(w, nil, err)
				return
			}
			v, err := f(q.ID)
			reply(w, v, err)
		}
	}
	m.HandleFunc("POST /api/restore", batch(func(id string) (any, error) { return e.Restore(id) }))
	m.HandleFunc("POST /api/purge", batch(func(id string) (any, error) {
		n, err := e.Purge(id)
		return map[string]int64{"freed": n}, err
	}))
	m.HandleFunc("POST /api/startup", func(w http.ResponseWriter, r *http.Request) {
		var q struct {
			ID string `json:"id"`
			On bool   `json:"on"`
		}
		if err := body(r, &q); err != nil {
			reply(w, nil, err)
			return
		}
		reply(w, ok, e.SetStartup(q.ID, q.On))
	})
	m.HandleFunc("POST /api/reveal", func(w http.ResponseWriter, r *http.Request) {
		var q struct{ Path string }
		if err := body(r, &q); err != nil {
			reply(w, nil, err)
			return
		}
		p := q.Path
		if !filepath.IsAbs(p) {
			p = filepath.Join(e.Home, p)
		}
		_, err := e.Run("open", "-R", p) // only ever shows a Finder window
		reply(w, ok, err)
	})
	m.HandleFunc("POST /api/settings/{pane}", func(w http.ResponseWriter, r *http.Request) {
		u := map[string]string{
			"access": "x-apple.systempreferences:com.apple.preference.security?Privacy_AllFiles",
			"login":  "x-apple.systempreferences:com.apple.LoginItems-Settings.extension",
		}[r.PathValue("pane")]
		if u == "" {
			http.NotFound(w, r)
			return
		}
		_, err := e.Run("open", u)
		reply(w, ok, err)
	})
	return m
}
