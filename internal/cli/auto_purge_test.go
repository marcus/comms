package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/marcus/comms/internal/app"
	"github.com/marcus/comms/internal/domain"
	"github.com/marcus/comms/internal/httpapi"
)

func TestAutoPurgePolicyFromEnvironment(t *testing.T) {
	defaults := app.AutoPurgePolicy{Interval: time.Hour, Grace: 24 * time.Hour}
	tests := []struct {
		name    string
		env     map[string]string
		want    app.AutoPurgePolicy
		wantErr string
	}{
		{name: "defaults on", want: defaults},
		{name: "explicit on", env: map[string]string{"COMMS_AUTO_PURGE": "1"}, want: defaults},
		{name: "off", env: map[string]string{"COMMS_AUTO_PURGE": " Off "}, want: app.AutoPurgePolicy{}},
		{name: "false ignores other settings", env: map[string]string{"COMMS_AUTO_PURGE": "false", "COMMS_AUTO_PURGE_INTERVAL": "bogus"}, want: app.AutoPurgePolicy{}},
		{name: "custom", env: map[string]string{"COMMS_AUTO_PURGE_INTERVAL": "15m", "COMMS_AUTO_PURGE_GRACE": "0"}, want: app.AutoPurgePolicy{Interval: 15 * time.Minute}},
		{name: "grace only", env: map[string]string{"COMMS_AUTO_PURGE_GRACE": " 72h "}, want: app.AutoPurgePolicy{Interval: time.Hour, Grace: 72 * time.Hour}},
		{name: "interval too short", env: map[string]string{"COMMS_AUTO_PURGE_INTERVAL": "5s"}, wantErr: "COMMS_AUTO_PURGE_INTERVAL"},
		{name: "interval malformed", env: map[string]string{"COMMS_AUTO_PURGE_INTERVAL": "hourly"}, wantErr: "COMMS_AUTO_PURGE_INTERVAL"},
		{name: "grace negative", env: map[string]string{"COMMS_AUTO_PURGE_GRACE": "-1h"}, wantErr: "COMMS_AUTO_PURGE_GRACE"},
		{name: "grace malformed", env: map[string]string{"COMMS_AUTO_PURGE_GRACE": "a day"}, wantErr: "COMMS_AUTO_PURGE_GRACE"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := autoPurgePolicy(func(name string) string { return tt.env[name] })
			if tt.wantErr != "" {
				if !errors.Is(err, domain.ErrInvalid) || !strings.Contains(err.Error(), tt.wantErr) {
					t.Fatalf("err=%v, want invalid argument naming %s", err, tt.wantErr)
				}
				return
			}
			if err != nil || got != tt.want {
				t.Fatalf("policy=%+v err=%v, want %+v", got, err, tt.want)
			}
		})
	}
	if got, err := autoPurgePolicy(nil); err != nil || got != defaults {
		t.Fatalf("nil getenv policy=%+v err=%v", got, err)
	}
}

// A malformed purge setting stops serve before it opens anything, with the
// stable invalid_argument contract.
func TestServeRejectsInvalidAutoPurgeEnvironment(t *testing.T) {
	var stdout, stderr bytes.Buffer
	env := map[string]string{"COMMS_AUTO_PURGE_INTERVAL": "soon"}
	code := Run(Env{Args: []string{"--json", "serve", "--socket", t.TempDir() + "/comms.sock", "--db", t.TempDir() + "/comms.db"}, Stdout: &stdout, Stderr: &stderr, Getenv: func(name string) string { return env[name] }})
	var envelope httpapi.ErrorEnvelope
	if err := json.Unmarshal(stderr.Bytes(), &envelope); err != nil {
		t.Fatalf("stderr=%q: %v", stderr.String(), err)
	}
	if code != 2 || envelope.Error.Code != "invalid_argument" || !strings.Contains(envelope.Error.Message, "COMMS_AUTO_PURGE_INTERVAL") || stdout.Len() != 0 {
		t.Fatalf("code=%d envelope=%+v stdout=%q", code, envelope, stdout.String())
	}
}
