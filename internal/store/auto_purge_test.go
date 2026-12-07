package store

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/marcus/comms/internal/app"
)

func purgeRunCount(t *testing.T, sys *testSystem) int {
	t.Helper()
	var n int
	if e := sys.adapter.read.QueryRowContext(context.Background(), "SELECT count(*) FROM purge_runs").Scan(&n); e != nil {
		t.Fatal(e)
	}
	return n
}

// The automatic purge removes a thread only after every message in it has been
// expired for the whole grace period, and writes nothing when nothing is due.
func TestAutoPurgeHonoursGraceAndLiveThreadContext(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	if e := sys.service.SetAutoPurgePolicy(app.AutoPurgePolicy{Interval: time.Hour, Grace: 24 * time.Hour}); e != nil {
		t.Fatal(e)
	}
	wren := join(t, sys.service, "wren", nil)
	topic := createTopic(t, sys.service, "tide-tables")
	follow(t, sys.service, wren, topic)
	publish := func(title string, after time.Duration) app.PeekRequest {
		t.Helper()
		m, e := sys.service.Publish(ctx, app.PublishRequest{Author: "wren", Topic: "tide-tables", Title: title, Body: "fictional body", Expiry: app.Expiry{After: after}})
		if e != nil {
			t.Fatal(e)
		}
		return app.PeekRequest{Message: string(m.ID)}
	}
	old := publish("long expired", time.Hour)
	recent := publish("recently expired", 30*time.Hour)
	ancestor := publish("expired ancestor", time.Hour)
	if _, e := sys.service.Reply(ctx, app.ReplyRequest{Author: "wren", Parent: ancestor.Message, Body: "still live", Expiry: app.Expiry{After: 100 * time.Hour}}); e != nil {
		t.Fatal(e)
	}

	// Nothing has expired: a pass checks, removes nothing and records no run.
	run, purged, e := sys.service.AutoPurge(ctx)
	if e != nil || purged || run.ID != "" {
		t.Fatalf("idle pass run=%+v purged=%v err=%v", run, purged, e)
	}
	// Expired, but inside the grace period: still nothing to do.
	sys.clock.Advance(2 * time.Hour)
	if _, purged, e = sys.service.AutoPurge(ctx); e != nil || purged {
		t.Fatalf("pass within grace purged=%v err=%v", purged, e)
	}
	if n := purgeRunCount(t, sys); n != 0 {
		t.Fatalf("idle passes wrote %d purge runs", n)
	}
	status, e := sys.service.RetentionStatus(ctx)
	if e != nil {
		t.Fatal(e)
	}
	if status.PurgeableMessages != 1 || status.LastRun != nil {
		t.Fatalf("status within grace=%+v", status)
	}
	if !status.AutoPurge.Enabled || status.AutoPurge.Interval != "1h0m0s" || status.AutoPurge.Grace != "24h0m0s" || status.AutoPurge.LastCheckedAt == nil || !status.AutoPurge.LastCheckedAt.Equal(sys.clock.Now()) {
		t.Fatalf("auto purge status=%+v", status.AutoPurge)
	}

	// 32h in: "long expired" has been expired for 31h, "recently expired" for
	// 2h, and the expired ancestor still has a live reply.
	sys.clock.Advance(30 * time.Hour)
	run, purged, e = sys.service.AutoPurge(ctx)
	if e != nil || !purged || run.RemovedMessages != 1 || !run.StartedAt.Equal(sys.clock.Now()) {
		t.Fatalf("due pass run=%+v purged=%v err=%v", run, purged, e)
	}
	if _, e = sys.adapter.Peek(ctx, old.Message, sys.clock.Now()); !errors.Is(e, app.ErrNotFound) {
		t.Fatalf("purged message error=%v", e)
	}
	var kept int
	if e = sys.adapter.read.QueryRowContext(ctx, "SELECT count(*) FROM messages WHERE id IN (?,?)", recent.Message, ancestor.Message).Scan(&kept); e != nil || kept != 2 {
		t.Fatalf("kept=%d err=%v; grace or live-thread context was not honoured", kept, e)
	}
	status, e = sys.service.RetentionStatus(ctx)
	if e != nil || status.LastRun == nil || status.LastRun.RemovedMessages != 1 || purgeRunCount(t, sys) != 1 {
		t.Fatalf("status after purge=%+v err=%v", status, e)
	}
	// Manual purge keeps its meaning: everything expired right now goes.
	manual, e := sys.service.Purge(ctx, app.PurgeRequest{})
	if e != nil || manual.RemovedMessages != 1 {
		t.Fatalf("manual purge=%+v err=%v", manual, e)
	}
	report, e := sys.service.Doctor(ctx)
	if e != nil || !report.Healthy {
		t.Fatalf("doctor=%+v err=%v", report, e)
	}
	if report.Checks["auto_purge"] != "enabled interval=1h0m0s grace=24h0m0s" || !strings.HasSuffix(report.Checks["last_purge"], " removed=1") || !strings.HasPrefix(report.Checks["last_purge"], "2026-09-05T20:00:00Z") {
		t.Fatalf("doctor checks=%v", report.Checks)
	}
}

func TestAutoPurgeDisabledByDefaultAndReported(t *testing.T) {
	sys := newTestSystem(t)
	ctx := context.Background()
	wren := join(t, sys.service, "wren", nil)
	topic := createTopic(t, sys.service, "tide-tables")
	follow(t, sys.service, wren, topic)
	if _, e := sys.service.Publish(ctx, app.PublishRequest{Author: "wren", Topic: "tide-tables", Title: "short", Body: "fictional body", Expiry: app.Expiry{After: time.Second}}); e != nil {
		t.Fatal(e)
	}
	sys.clock.Advance(time.Hour)
	if _, purged, e := sys.service.AutoPurge(ctx); e != nil || purged {
		t.Fatalf("disabled pass purged=%v err=%v", purged, e)
	}
	status, e := sys.service.RetentionStatus(ctx)
	if e != nil || status.AutoPurge.Enabled || status.AutoPurge.LastCheckedAt != nil || status.PurgeableMessages != 1 {
		t.Fatalf("status=%+v err=%v", status, e)
	}
	report, e := sys.service.Doctor(ctx)
	if e != nil || !report.Healthy || report.Checks["auto_purge"] != "disabled" || report.Checks["last_purge"] != "never" {
		t.Fatalf("doctor=%+v err=%v", report, e)
	}
	if e = sys.service.SetAutoPurgePolicy(app.AutoPurgePolicy{Interval: time.Hour, Grace: -time.Second}); e == nil {
		t.Fatal("negative grace accepted")
	}
}
