package store

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/marcus/comms/internal/app"
)

func idempotencyRecords(t *testing.T, sys *testSystem, like string) int {
	t.Helper()
	var count int
	if err := sys.adapter.read.QueryRowContext(context.Background(), "SELECT count(*) FROM idempotency_keys WHERE response_json LIKE ?", "%"+like+"%").Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// A recorded mutation response copies the message body. Purge must not leave
// that copy behind once the message itself is gone.
func TestPurgeRemovesExpiredIdempotencyRecords(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	ada := join(t, sys.service, "ada", nil)
	follow(t, sys.service, ada, createTopic(t, sys.service, "handover"))
	const marker = "lantern-quartz-body"
	request := app.PublishRequest{Mutation: app.Mutation{ClientID: "client-ada", RequestID: "request-1"}, Author: "ada", Topic: "handover", Title: "Notes", Body: marker, Expiry: app.Expiry{After: time.Hour}}
	first, err := sys.service.Publish(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if got := idempotencyRecords(t, sys, marker); got != 1 {
		t.Fatalf("recorded responses holding the body=%d, want 1", got)
	}

	// Inside the replay window a purge keeps the record, and a retry returns
	// the original message instead of publishing a second one.
	sys.clock.Advance(app.IdempotencyRetention - time.Minute)
	if run, err := sys.service.Purge(ctx, app.PurgeRequest{}); err != nil || run.RemovedMessages != 1 {
		t.Fatalf("purge inside window=%#v %v", run, err)
	}
	if got := idempotencyRecords(t, sys, marker); got != 1 {
		t.Fatalf("record removed inside the replay window: %d", got)
	}
	replay, err := sys.service.Publish(ctx, request)
	if err != nil || replay.ID != first.ID {
		t.Fatalf("replay=%v %v, want original %s", replay.ID, err, first.ID)
	}

	// A dry run never deletes.
	sys.clock.Advance(2 * time.Minute)
	if _, err := sys.service.Purge(ctx, app.PurgeRequest{DryRun: true}); err != nil {
		t.Fatal(err)
	}
	if got := idempotencyRecords(t, sys, marker); got != 1 {
		t.Fatalf("dry run removed the record: %d", got)
	}

	// Past the window the copy of the body goes, while a record made just now
	// (this purge's own) stays.
	run, err := sys.service.Purge(ctx, app.PurgeRequest{Mutation: app.Mutation{ClientID: "client-ops", RequestID: "purge-1"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := idempotencyRecords(t, sys, marker); got != 0 {
		t.Fatalf("purged message body still stored in %d idempotency record(s)", got)
	}
	again, err := sys.service.Purge(ctx, app.PurgeRequest{Mutation: app.Mutation{ClientID: "client-ops", RequestID: "purge-1"}})
	if err != nil || again.ID != run.ID {
		t.Fatalf("recent purge was not replayed: %#v %v", again, err)
	}
	if !strings.HasPrefix(string(run.ID), "prg_") {
		t.Fatalf("run=%#v", run)
	}
}
