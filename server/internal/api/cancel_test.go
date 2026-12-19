package api

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// lockedBuf is a log sink the server's goroutines may write to.
type lockedBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuf) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}

func (l *lockedBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// The settings page cancels a sync preview it no longer wants (newer rules,
// page left, a run ended). That is no server failure: nothing is logged as
// an error.
func TestCancelledPreviewIsNoServerError(t *testing.T) {
	env := newAPIEnv(t)
	var buf lockedBuf
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(old) })

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	req := httptest.NewRequestWithContext(ctx, http.MethodPost, "/api/hardcover/sync/preview", strings.NewReader(""))
	rec := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if log := buf.String(); strings.Contains(log, "HTTP-900") || !strings.Contains(log, "HTTP-901") {
		t.Errorf("log of a cancelled preview:\n%s", log)
	}

	// A real failure is still one.
	buf.Reset()
	req = httptest.NewRequest(http.MethodPost, "/api/hardcover/sync/preview", strings.NewReader(""))
	env.st.Close() // the database is gone
	rec = httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(rec, req)
	if rec.Code != http.StatusInternalServerError || !strings.Contains(buf.String(), "HTTP-900") {
		t.Errorf("failed preview: %d, log:\n%s", rec.Code, buf.String())
	}
}
