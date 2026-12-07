package app

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/marcus/comms/internal/domain"
)

type maintenanceFake struct {
	purgeable int64
	statusAt  []time.Time
	purges    []PurgeRequest
	purgeErr  error
}

func (*maintenanceFake) Handshake(context.Context) (Handshake, error) { return Handshake{}, nil }
func (f *maintenanceFake) RetentionStatus(_ context.Context, now time.Time) (RetentionStatus, error) {
	f.statusAt = append(f.statusAt, now)
	return RetentionStatus{PurgeableMessages: f.purgeable}, nil
}
func (f *maintenanceFake) Purge(_ context.Context, req PurgeRequest, id domain.PurgeRunID, now time.Time) (PurgeRun, error) {
	f.purges = append(f.purges, req)
	return PurgeRun{ID: id, StartedAt: now, RemovedMessages: f.purgeable}, f.purgeErr
}
func (*maintenanceFake) Snapshot(context.Context) (Snapshot, error)   { return Snapshot{}, nil }
func (*maintenanceFake) Doctor(context.Context) (DoctorReport, error) { return DoctorReport{}, nil }

func TestAutoPurgeWritesOnlyWhenSomethingIsDue(t *testing.T) {
	now := time.Date(2026, 9, 4, 12, 0, 0, 0, time.UTC)
	fake := &maintenanceFake{}
	service := NewServiceWithStores(nil, nil, nil, fake, domain.FixedClock{Time: now})
	ctx := context.Background()

	// Disabled is the zero value: no store access at all.
	if _, purged, err := service.AutoPurge(ctx); err != nil || purged || len(fake.statusAt) != 0 {
		t.Fatalf("disabled pass purged=%v err=%v reads=%d", purged, err, len(fake.statusAt))
	}
	if err := service.SetAutoPurgePolicy(AutoPurgePolicy{Interval: time.Hour, Grace: 6 * time.Hour}); err != nil {
		t.Fatal(err)
	}
	cutoff := now.Add(-6 * time.Hour)

	if _, purged, err := service.AutoPurge(ctx); err != nil || purged {
		t.Fatalf("idle pass purged=%v err=%v", purged, err)
	}
	if len(fake.purges) != 0 || len(fake.statusAt) != 1 || !fake.statusAt[0].Equal(cutoff) {
		t.Fatalf("idle pass purges=%d status reads=%v", len(fake.purges), fake.statusAt)
	}

	fake.purgeable = 3
	run, purged, err := service.AutoPurge(ctx)
	if err != nil || !purged || run.RemovedMessages != 3 || !run.StartedAt.Equal(now) {
		t.Fatalf("due pass run=%+v purged=%v err=%v", run, purged, err)
	}
	if len(fake.purges) != 1 || fake.purges[0].DryRun || fake.purges[0].Before == nil || !fake.purges[0].Before.Equal(cutoff) {
		t.Fatalf("purge requests=%+v", fake.purges)
	}

	// A failed pass reports the error and does not count as a completed check.
	status, _ := service.RetentionStatus(ctx)
	checked := status.AutoPurge.LastCheckedAt
	fake.purgeErr = ErrOverloaded
	if _, purged, err = service.AutoPurge(ctx); !errors.Is(err, ErrOverloaded) || purged {
		t.Fatalf("failed pass purged=%v err=%v", purged, err)
	}
	status, _ = service.RetentionStatus(ctx)
	if checked == nil || status.AutoPurge.LastCheckedAt == nil || !status.AutoPurge.LastCheckedAt.Equal(*checked) {
		t.Fatalf("last checked before=%v after=%v", checked, status.AutoPurge.LastCheckedAt)
	}
}
