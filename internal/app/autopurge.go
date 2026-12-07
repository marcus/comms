package app

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/marcus/comms/internal/domain"
)

const (
	// DefaultAutoPurgeInterval is how often a daemon looks for purgeable threads.
	DefaultAutoPurgeInterval = time.Hour
	// MinAutoPurgeInterval keeps a misconfigured daemon from spinning on the store.
	MinAutoPurgeInterval = time.Minute
	// DefaultAutoPurgeGrace keeps a fully expired thread on disk for a day, so
	// an operator can still export it or purge by hand on their own schedule.
	DefaultAutoPurgeGrace = 24 * time.Hour
)

// AutoPurgePolicy configures the daemon's automatic purge. The zero value is
// disabled. Grace delays removal past expiry: a thread is removed only when
// every message in it has been expired for at least that long.
type AutoPurgePolicy struct {
	Interval time.Duration
	Grace    time.Duration
}

func (p AutoPurgePolicy) Enabled() bool { return p.Interval > 0 }

func (p AutoPurgePolicy) Validate() error {
	if p.Interval < 0 || p.Grace < 0 {
		return fmt.Errorf("%w: automatic purge interval and grace must not be negative", domain.ErrInvalid)
	}
	return nil
}

// AutoPurgeStatus is the retention-status projection of the policy.
// LastCheckedAt is daemon-lifetime memory: it is absent until this process has
// completed a check, and resets on restart. Durable evidence of a removal is
// RetentionStatus.LastRun.
type AutoPurgeStatus struct {
	Enabled       bool       `json:"enabled"`
	Interval      string     `json:"interval,omitempty"`
	Grace         string     `json:"grace,omitempty"`
	LastCheckedAt *time.Time `json:"last_checked_at,omitempty"`
}

func (s AutoPurgeStatus) summary() string {
	if !s.Enabled {
		return "disabled"
	}
	return fmt.Sprintf("enabled interval=%s grace=%s", s.Interval, s.Grace)
}

type autoPurgeState struct {
	mu          sync.Mutex
	policy      AutoPurgePolicy
	lastChecked *time.Time
}

func (a *autoPurgeState) status() AutoPurgeStatus {
	a.mu.Lock()
	defer a.mu.Unlock()
	if !a.policy.Enabled() {
		return AutoPurgeStatus{}
	}
	out := AutoPurgeStatus{Enabled: true, Interval: a.policy.Interval.String(), Grace: a.policy.Grace.String()}
	if a.lastChecked != nil {
		at := *a.lastChecked
		out.LastCheckedAt = &at
	}
	return out
}

// SetAutoPurgePolicy declares the policy the owning process runs, so retention
// status and doctor can report it. It does not start a timer: the process
// that owns the service calls AutoPurge on its own schedule.
func (s *Service) SetAutoPurgePolicy(policy AutoPurgePolicy) error {
	if err := policy.Validate(); err != nil {
		return err
	}
	s.autoPurge.mu.Lock()
	defer s.autoPurge.mu.Unlock()
	s.autoPurge.policy = policy
	return nil
}

// AutoPurge runs one automatic pass. It reads the purgeable count at the grace
// cutoff first and submits a purge only when something is eligible, so an idle
// store gains no purge-run rows and takes no write. The boolean reports
// whether a purge was submitted.
func (s *Service) AutoPurge(ctx context.Context) (PurgeRun, bool, error) {
	s.autoPurge.mu.Lock()
	policy := s.autoPurge.policy
	s.autoPurge.mu.Unlock()
	if !policy.Enabled() {
		return PurgeRun{}, false, nil
	}
	now := s.clock.Now()
	cutoff := now.Add(-policy.Grace)
	status, err := s.maintenance.RetentionStatus(ctx, cutoff)
	if err != nil {
		return PurgeRun{}, false, err
	}
	var run PurgeRun
	purged := status.PurgeableMessages > 0
	if purged {
		if run, err = s.Purge(ctx, PurgeRequest{Before: &cutoff}); err != nil {
			return PurgeRun{}, false, err
		}
	}
	s.autoPurge.mu.Lock()
	s.autoPurge.lastChecked = &now
	s.autoPurge.mu.Unlock()
	return run, purged, nil
}
