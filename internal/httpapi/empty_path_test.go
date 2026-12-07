package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
	"github.com/marcus/comms/internal/store"
)

// An empty identifier must be the caller's invalid_argument on every route,
// never a redirect, a neighbouring route, or an internal error.
func TestEmptyPathIdentifierIsInvalidArgument(t *testing.T) {
	ctx := context.Background()
	adapter, err := store.Open(ctx, store.Options{Path: filepath.Join(t.TempDir(), "comms.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = adapter.Close() }()
	svc := app.NewService(adapter, domain.UTCClock{})
	defer func() { _ = svc.Close() }()
	if _, err := svc.Join(ctx, app.JoinRequest{Handle: "ada"}); err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(svc)
	for _, tc := range []struct {
		method, path, body, message string
	}{
		{http.MethodPost, "/v1/messages//reactions", `{"reaction":"ok"}`, "message id is required"},
		{http.MethodPost, "/v1/messages//replies", `{"body":"text"}`, "message id is required"},
		{http.MethodPost, "/v1/messages//read-through", `{}`, "message id is required"},
		{http.MethodGet, "/v1/messages//receipts", "", "message id is required"},
		{http.MethodGet, "/v1/messages//thread", "", "message id is required"},
		{http.MethodGet, "/v1/messages/", "", "message id is required"},
		{http.MethodGet, "/v1/topics/", "", "topic is required"},
		{http.MethodGet, "/v1/topics//messages", "", "topic is required"},
		{http.MethodPut, "/v1/topics//subscription", `{}`, "topic is required"},
		{http.MethodPatch, "/v1/topics/", `{"name":"renamed"}`, "topic is required"},
		{http.MethodPost, "/v1/topics//archive", `{}`, "topic is required"},
		{http.MethodGet, "/v1/agents/", "", "agent is required"},
		{http.MethodGet, "/v1/agents//wait?timeout=1s", "", "agent is required"},
		{http.MethodPost, "/v1/agents//retire", `{}`, "agent is required"},
	} {
		req := httptest.NewRequest(tc.method, tc.path, strings.NewReader(tc.body))
		req.Header.Set(AgentHeader, "ada")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var envelope ErrorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &envelope); err != nil {
			t.Fatalf("%s %s: status=%d, body is not an error envelope: %q", tc.method, tc.path, rec.Code, rec.Body.String())
		}
		if rec.Code != http.StatusBadRequest || envelope.Error.Code != "invalid_argument" || !strings.Contains(envelope.Error.Message, tc.message) {
			t.Errorf("%s %s: status=%d error=%+v, want 400 invalid_argument %q", tc.method, tc.path, rec.Code, envelope.Error, tc.message)
		}
	}
	// Complete paths keep their existing answers.
	for _, tc := range []struct {
		method, path string
		status       int
		code         string
	}{
		{http.MethodGet, "/v1/agents", http.StatusOK, ""},
		{http.MethodGet, "/v1/agents/ada", http.StatusOK, ""},
		{http.MethodGet, "/v1/messages/msg_missing", http.StatusNotFound, "not_found"},
		{http.MethodGet, "/v1/nowhere/", http.StatusNotFound, "not_found"},
		{http.MethodDelete, "/v1/agents/ada", http.StatusMethodNotAllowed, "method_not_allowed"},
	} {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if rec.Code != tc.status || (tc.code != "" && !strings.Contains(rec.Body.String(), `"code":"`+tc.code+`"`)) {
			t.Errorf("%s %s: status=%d body=%s", tc.method, tc.path, rec.Code, rec.Body.String())
		}
	}
}
