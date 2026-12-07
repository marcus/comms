package service

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/httpapi"
)

type lockedBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}
func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

// A running service removes expired threads on its own: no client ever calls
// the purge endpoint here.
func TestServicePurgesExpiredMessagesWithoutAClient(t *testing.T) {
	logs := &lockedBuffer{}
	srv := startTestServer(t, Config{AutoPurge: app.AutoPurgePolicy{Interval: 25 * time.Millisecond}, Log: logs})
	ctx := context.Background()
	var joined app.JoinResponse
	if err := srv.client.Do(ctx, http.MethodPost, "/v1/agents/join", nil, map[string]any{"handle": "heron"}, &joined); err != nil {
		t.Fatal(err)
	}
	if err := srv.client.Do(ctx, http.MethodPost, "/v1/agents/join", nil, map[string]any{"handle": "otter"}, &struct{}{}); err != nil {
		t.Fatal(err)
	}
	author := httpapi.NewUnixClient(srv.socket, string(joined.Agent.ID))
	send := func(title, expiresIn string) {
		t.Helper()
		if err := author.Do(ctx, http.MethodPost, "/v1/direct-messages", nil, map[string]any{"agent": "otter", "title": title, "body": "fictional body", "expires_in": expiresIn}, &struct{}{}); err != nil {
			t.Fatal(err)
		}
	}
	send("short lived", "50ms")
	// A separate thread in the same topic stays live and must survive.
	send("long lived", "1h")

	var status app.RetentionStatus
	deadline := time.Now().Add(10 * time.Second)
	for {
		if err := srv.client.Do(ctx, http.MethodGet, "/v1/retention", nil, nil, &status); err != nil {
			t.Fatal(err)
		}
		if status.LastRun != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("no automatic purge ran; status=%+v", status)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if status.LastRun.RemovedMessages != 1 || status.LiveMessages != 1 || status.ExpiredMessages != 0 || status.PurgeableMessages != 0 {
		t.Fatalf("status=%+v last=%+v", status, status.LastRun)
	}
	if !status.AutoPurge.Enabled || status.AutoPurge.Interval != "25ms" || status.AutoPurge.Grace != "0s" || status.AutoPurge.LastCheckedAt == nil {
		t.Fatalf("auto purge=%+v", status.AutoPurge)
	}
	var doctor app.DoctorReport
	if err := srv.client.Do(ctx, http.MethodGet, "/v1/doctor", nil, nil, &doctor); err != nil {
		t.Fatal(err)
	}
	if !doctor.Healthy || doctor.Checks["auto_purge"] != "enabled interval=25ms grace=0s" || !strings.HasSuffix(doctor.Checks["last_purge"], " removed=1") {
		t.Fatalf("doctor=%+v", doctor)
	}
	if got := logs.String(); !strings.Contains(got, "automatic purge removed 1 expired messages") {
		t.Fatalf("log=%q", got)
	}
	// Shutdown must stop the loop cleanly; the cleanup fails on a Run error.
	srv.cancel()
	if err := srv.wait(); err != nil {
		t.Fatalf("shutdown: %v", err)
	}
}

func TestServiceWithoutPolicyNeverPurges(t *testing.T) {
	srv := startTestServer(t, Config{})
	var status app.RetentionStatus
	if err := srv.client.Do(context.Background(), http.MethodGet, "/v1/retention", nil, nil, &status); err != nil {
		t.Fatal(err)
	}
	if status.AutoPurge.Enabled || status.AutoPurge.LastCheckedAt != nil {
		t.Fatalf("auto purge=%+v", status.AutoPurge)
	}
}
