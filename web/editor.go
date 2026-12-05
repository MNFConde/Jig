package web

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"

	"jig/core"
)

const (
	leaseTTL       = 14 * time.Second
	activeCloseLag = 1500 * time.Millisecond
	startupGrace   = 15 * time.Second
)

// Editor serves the browser editor and owns only its per-page leases.
type Editor struct {
	service *core.Service
	assets  fs.FS
	leases  *editorLeases
}

// NewEditor creates an editor-only HTTP handler. assets should be the built
// web/dist directory; a nil filesystem serves a diagnostic page instead.
func NewEditor(service *core.Service, assets fs.FS) *Editor {
	return &Editor{service: service, assets: assets, leases: newEditorLeases()}
}

// Handler returns the isolated editor HTTP handler. It must be installed on a
// dedicated listener and server, never on the long-lived Agent server.
func (e *Editor) Handler() http.Handler {
	mux := http.NewServeMux()
	api := New(e.service)
	mux.HandleFunc("/api/v1/workflows/validate", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": apiError{"invalid_request", "method not allowed"}})
			return
		}
		api.ServeHTTP(w, r)
	})
	mux.HandleFunc("/api/v1/workflows/publish", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": apiError{"invalid_request", "method not allowed"}})
			return
		}
		api.ServeHTTP(w, r)
	})
	mux.HandleFunc("POST /api/v1/editor/leases", e.createLease)
	mux.HandleFunc("POST /api/v1/editor/leases/{id}/heartbeat", e.heartbeat)
	mux.HandleFunc("POST /api/v1/editor/leases/{id}/release", e.release)
	mux.HandleFunc("/", e.static)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := validateLocalOrigin(r); err != nil {
			writeJSON(w, http.StatusBadRequest, struct {
				Error apiError `json:"error"`
			}{apiError{"invalid_request", err.Error()}})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/v1/editor/leases") && r.Header.Get("Origin") == "" {
			writeJSON(w, http.StatusBadRequest, struct {
				Error apiError `json:"error"`
			}{apiError{"invalid_request", "Origin is required for editor lease operations"}})
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") && r.URL.Path != "/api/v1/workflows/validate" && r.URL.Path != "/api/v1/workflows/publish" && !validEditorLeasePath(r.URL.Path) {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": apiError{"not_found", "resource not found"}})
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func validEditorLeasePath(path string) bool {
	if path == "/api/v1/editor/leases" {
		return true
	}
	parts := strings.Split(strings.Trim(path, "/"), "/")
	return len(parts) == 6 && parts[0] == "api" && parts[1] == "v1" && parts[2] == "editor" && parts[3] == "leases" && parts[4] != "" && (parts[5] == "heartbeat" || parts[5] == "release")
}

func (e *Editor) createLease(w http.ResponseWriter, r *http.Request) {
	if !emptyEditorRequest(w, r, false) {
		return
	}
	var raw [24]byte
	if _, err := rand.Read(raw[:]); err != nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"error": apiError{"internal_error", "could not create editor lease"}})
		return
	}
	id := hex.EncodeToString(raw[:])
	if !e.leases.create(id, time.Now()) {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"error": apiError{"editor_closing", "editor service is shutting down"}})
		return
	}
	writeJSON(w, http.StatusCreated, struct {
		LeaseID string `json:"lease_id"`
	}{id})
}

func (e *Editor) heartbeat(w http.ResponseWriter, r *http.Request) {
	if !emptyEditorRequest(w, r, false) {
		return
	}
	if !e.leases.renew(r.PathValue("id"), time.Now()) {
		writeJSON(w, http.StatusNotFound, map[string]any{"error": apiError{"not_found", "editor lease not found"}})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (e *Editor) release(w http.ResponseWriter, r *http.Request) {
	if !emptyEditorRequest(w, r, true) {
		return
	}
	e.leases.release(r.PathValue("id"), time.Now())
	w.WriteHeader(http.StatusNoContent)
}

// emptyEditorRequest permits sendBeacon's empty text/plain body and an empty
// JSON object from fetch. It rejects arbitrary data and caps the request body.
func emptyEditorRequest(w http.ResponseWriter, r *http.Request, allowBeacon bool) bool {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": apiError{"invalid_request", "POST is required"}})
		return false
	}
	mediaType, params, mediaErr := mime.ParseMediaType(r.Header.Get("Content-Type"))
	payload, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 16))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": apiError{"invalid_request", "invalid editor lease body"}})
		return false
	}
	validJSON := mediaErr == nil && mediaType == "application/json" && (params["charset"] == "" || strings.EqualFold(params["charset"], "utf-8")) && (len(payload) == 0 || strings.TrimSpace(string(payload)) == "{}")
	validBeacon := allowBeacon && mediaErr == nil && mediaType == "text/plain" && len(payload) == 0
	if !validJSON && !validBeacon {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": apiError{"invalid_request", "editor lease body must be empty or an empty JSON object"}})
		return false
	}
	return true
}

func (e *Editor) static(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"error": apiError{"invalid_request", "method not allowed"}})
		return
	}
	if e.assets == nil {
		http.Error(w, "editor assets are not available; build web/dist first", http.StatusServiceUnavailable)
		return
	}
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "." || name == "" {
		name = "index.html"
	}
	data, err := fs.ReadFile(e.assets, name)
	if err != nil {
		if !strings.Contains(path.Base(name), ".") {
			name = "index.html"
			data, err = fs.ReadFile(e.assets, name)
		}
	}
	if err != nil {
		http.NotFound(w, r)
		return
	}
	info, err := fs.Stat(e.assets, name)
	if err != nil || info.IsDir() {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Cache-Control", "no-cache")
	http.ServeContent(w, r, path.Base(name), info.ModTime(), bytes.NewReader(data))
}

type editorLeases struct {
	mu        sync.Mutex
	active    map[string]time.Time
	wake      chan struct{}
	startedAt time.Time
	hadLease  bool
	closeAt   time.Time
	closing   bool
}

func newEditorLeases() *editorLeases {
	return &editorLeases{active: make(map[string]time.Time), wake: make(chan struct{}, 1), startedAt: time.Now()}
}

func (l *editorLeases) signal() {
	select {
	case l.wake <- struct{}{}:
	default:
	}
}

func (l *editorLeases) create(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closing {
		return false
	}
	for leaseID, lastSeen := range l.active {
		if now.Sub(lastSeen) >= leaseTTL {
			delete(l.active, leaseID)
		}
	}
	l.hadLease = true
	l.closeAt = time.Time{}
	l.active[id] = now
	l.signal()
	return true
}

func (l *editorLeases) renew(id string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	lastSeen, ok := l.active[id]
	if !ok || now.Sub(lastSeen) >= leaseTTL || l.closing {
		return false
	}
	l.active[id] = now
	l.signal()
	return true
}

func (l *editorLeases) release(id string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	lastSeen, ok := l.active[id]
	if !ok {
		return
	}
	delete(l.active, id)
	if len(l.active) == 0 && !l.closing {
		if now.Sub(lastSeen) >= leaseTTL {
			l.closeAt = now
		} else {
			l.closeAt = now.Add(activeCloseLag)
		}
	}
	l.signal()
}

// Wait returns when all pages have released their leases or their leases have
// expired. It also bounds startup if the browser never opens the editor.
func (l *editorLeases) Wait(ctxDone <-chan struct{}) {
	for {
		l.mu.Lock()
		now := time.Now()
		allExpired := len(l.active) > 0
		for id, lastSeen := range l.active {
			if now.Sub(lastSeen) >= leaseTTL {
				delete(l.active, id)
			} else {
				allExpired = false
			}
		}
		if len(l.active) == 0 && !l.closing {
			if allExpired {
				l.closeAt = now
			} else if l.hadLease && l.closeAt.IsZero() {
				l.closeAt = now.Add(activeCloseLag)
			} else if !l.hadLease {
				l.closeAt = l.startedAt.Add(startupGrace)
			}
		}
		done := !l.closeAt.IsZero() && !now.Before(l.closeAt)
		if done {
			l.closing = true
		}
		closeAt := l.closeAt
		for _, lastSeen := range l.active {
			expiresAt := lastSeen.Add(leaseTTL)
			if closeAt.IsZero() || expiresAt.Before(closeAt) {
				closeAt = expiresAt
			}
		}
		l.mu.Unlock()
		if done {
			return
		}
		var timer <-chan time.Time
		if !closeAt.IsZero() {
			d := time.Until(closeAt)
			if d < 0 {
				d = 0
			}
			t := time.NewTimer(d)
			timer = t.C
			select {
			case <-ctxDone:
				t.Stop()
				return
			case <-l.wake:
				t.Stop()
			case <-timer:
			}
			continue
		}
		select {
		case <-ctxDone:
			return
		case <-l.wake:
		}
	}
}

// LeaseCount reports the number of currently registered pages.
func (e *Editor) LeaseCount() int {
	e.leases.mu.Lock()
	defer e.leases.mu.Unlock()
	return len(e.leases.active)
}

// WaitForIdle waits until the editor's page leases expire or are released.
func (e *Editor) WaitForIdle(ctxDone <-chan struct{}) { e.leases.Wait(ctxDone) }
