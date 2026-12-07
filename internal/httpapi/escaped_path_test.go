package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
	"github.com/marcus/comms/internal/store"
)

// A topic name may contain a slash. A client escapes it as %2F, and that must
// stay one path segment: the topic has to be reachable by the name it was
// created with.
func TestTopicNameWithSlashIsAddressableByName(t *testing.T) {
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
	const name = "team/build status"
	topic, err := svc.CreateTopic(ctx, app.CreateTopicRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	handler := NewHandler(svc)
	do := func(method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set(AgentHeader, "ada")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: status=%d body=%q", method, path, rec.Code, rec.Body.String())
		}
		return rec.Code, out
	}
	ref := "/v1/topics/" + url.PathEscape(name)
	if code, out := do(http.MethodGet, ref, ""); code != http.StatusOK || out["data"].(map[string]any)["id"] != string(topic.ID) {
		t.Fatalf("get by name: %d %v", code, out)
	}
	if code, out := do(http.MethodPut, ref+"/subscription", `{}`); code != http.StatusOK {
		t.Fatalf("follow by name: %d %v", code, out)
	}
	if _, err := svc.Publish(ctx, app.PublishRequest{Author: "ada", Topic: name, Title: "Nightly", Body: "Green"}); err != nil {
		t.Fatal(err)
	}
	if code, out := do(http.MethodGet, ref+"/messages", ""); code != http.StatusOK || len(out["data"].(map[string]any)["items"].([]any)) != 1 {
		t.Fatalf("messages by name: %d %v", code, out)
	}
	if code, out := do(http.MethodPatch, ref, `{"description":"Build reports"}`); code != http.StatusOK {
		t.Fatalf("update by name: %d %v", code, out)
	}
	if code, out := do(http.MethodDelete, ref+"/subscription", `{}`); code != http.StatusOK {
		t.Fatalf("unfollow by name: %d %v", code, out)
	}
	if code, out := do(http.MethodPost, ref+"/archive", `{}`); code != http.StatusOK {
		t.Fatalf("archive by name: %d %v", code, out)
	}
	// An unescaped slash is still a different, unknown route.
	if code, out := do(http.MethodGet, "/v1/topics/team/build", ""); code != http.StatusNotFound || out["error"].(map[string]any)["message"] != "route not found" {
		t.Fatalf("unescaped: %d %v", code, out)
	}
}
