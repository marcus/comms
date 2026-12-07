package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
	"github.com/marcus/comms/internal/store"
)

func TestKindFilterNoneHTTPBoundary(t *testing.T) {
	adapter, err := store.Open(context.Background(), store.Options{Path: filepath.Join(t.TempDir(), "comms.db")})
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = adapter.Close() }()
	svc := app.NewService(adapter, domain.UTCClock{})
	defer func() { _ = svc.Close() }()
	ctx := context.Background()
	for _, handle := range []string{"wren", "juno"} {
		if _, err := svc.Join(ctx, app.JoinRequest{Handle: handle}); err != nil {
			t.Fatal(err)
		}
	}
	plain, err := svc.DirectSend(ctx, app.DirectSendRequest{Author: "juno", Recipient: "wren", Title: "review ready", Body: "sender set no kind"})
	if err != nil {
		t.Fatal(err)
	}
	ready, err := svc.DirectSend(ctx, app.DirectSendRequest{Author: "juno", Recipient: "wren", Title: "labelled", Body: "body", Kind: "ready"})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(svc)
	call := func(method, target, body string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, target, strings.NewReader(body))
		request.Header.Set(AgentHeader, "wren")
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, request)
		return recorder
	}
	for _, tc := range []struct {
		target string
		want   []domain.MessageID
	}{
		{"/v1/inbox?kind=ready", []domain.MessageID{ready.ID}},
		{"/v1/inbox?kind=_none", []domain.MessageID{plain.ID}},
		{"/v1/inbox?kind=_none,ready&unread=true", []domain.MessageID{plain.ID, ready.ID}},
		{"/v1/wait?kind=_none&timeout=1s", []domain.MessageID{plain.ID}},
		{"/v1/wait?kind=ready,_none&timeout=1s", []domain.MessageID{plain.ID, ready.ID}},
	} {
		recorder := call(http.MethodGet, tc.target, "")
		if recorder.Code != http.StatusOK {
			t.Fatalf("%s=%d %s", tc.target, recorder.Code, recorder.Body.String())
		}
		var envelope struct {
			Data struct {
				Items []domain.Message `json:"items"`
			} `json:"data"`
		}
		if err := json.Unmarshal(recorder.Body.Bytes(), &envelope); err != nil {
			t.Fatal(err)
		}
		var got []domain.MessageID
		for _, item := range envelope.Data.Items {
			got = append(got, item.ID)
		}
		// Ordering is covered at the store; this boundary checks membership.
		slices.Sort(got)
		want := slices.Clone(tc.want)
		slices.Sort(want)
		if !slices.Equal(got, want) {
			t.Fatalf("%s got %v want %v", tc.target, got, want)
		}
	}
	// Malformed filters and the reserved label as a message kind keep the
	// invalid_argument contract.
	for _, tc := range []struct{ method, target, body string }{
		{http.MethodGet, "/v1/inbox?kind=ready,", ""},
		{http.MethodGet, "/v1/wait?kind=_None&timeout=1s", ""},
		{http.MethodPost, "/v1/direct-messages", `{"agent":"juno","title":"bad","kind":"_none","body":"x"}`},
	} {
		recorder := call(tc.method, tc.target, tc.body)
		if recorder.Code != http.StatusBadRequest || !strings.Contains(recorder.Body.String(), `"code":"invalid_argument"`) {
			t.Fatalf("%s %s=%d %s", tc.method, tc.target, recorder.Code, recorder.Body.String())
		}
	}
}
