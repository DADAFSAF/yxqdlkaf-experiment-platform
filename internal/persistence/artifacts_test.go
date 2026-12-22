package persistence

import (
	"database/sql"
	"testing"
	"time"
)

func TestArtifactRetentionUsesOriginalDeadline(t *testing.T) {
	now := time.Date(2026, 1, 15, 10, 0, 0, 0, time.UTC)
	validTime := func(value time.Time) sql.NullTime { return sql.NullTime{Time: value, Valid: true} }
	retention := sql.NullInt64{Int64: DefaultUploadRetention.Milliseconds(), Valid: true}
	tests := []struct {
		name                   string
		finished, uploadExpiry sql.NullTime
		retention              sql.NullInt64
		retained               bool
		state                  string
		wantDeadline           time.Time
		wantDue                bool
		wantReady              bool
	}{
		{name: "waiting for producer termination", retention: retention, state: "available", wantReady: true},
		{name: "finished before deadline", finished: validTime(now.Add(-DefaultUploadRetention + time.Second)),
			retention: retention, state: "available", wantDeadline: now.Add(time.Second), wantReady: true},
		{name: "producer deadline reached", finished: validTime(now.Add(-DefaultUploadRetention)),
			retention: retention, state: "available", wantDeadline: now, wantDue: true},
		{name: "upload uses original deadline", uploadExpiry: validTime(now.Add(-time.Second)), state: "available",
			wantDeadline: now.Add(-time.Second), wantDue: true},
		{name: "explicitly retained", uploadExpiry: validTime(now.Add(-time.Hour)), retained: true, state: "available", wantReady: true},
		{name: "cleanup pending", uploadExpiry: validTime(now.Add(-time.Hour)), state: "cleanup_pending",
			wantDeadline: now.Add(-time.Hour), wantDue: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := IndexedArtifact{Retained: tc.retained, Availability: tc.state}
			if err := result.resolveAvailability(now, tc.uploadExpiry, tc.finished, tc.retention); err != nil {
				t.Fatal(err)
			}
			if tc.wantDeadline.IsZero() {
				if result.ExpiresAt != nil {
					t.Fatalf("unexpected deadline %s", result.ExpiresAt)
				}
			} else if result.ExpiresAt == nil || !result.ExpiresAt.Equal(tc.wantDeadline) {
				t.Fatalf("deadline = %v, want %v", result.ExpiresAt, tc.wantDeadline)
			}
			if result.ExpiredForNewUse != tc.wantDue || result.Available != tc.wantReady {
				t.Fatalf("due = %t, ready = %t", result.ExpiredForNewUse, result.Available)
			}
		})
	}
}
