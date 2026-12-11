package winfsp

import (
	"context"
	"errors"
	"testing"
)

func TestEnsureInstalled(t *testing.T) {
	for _, tt := range []struct {
		name          string
		before, after bool
		result        int
		want          error
	}{
		{"already available", true, true, 0, nil},
		{"installed and detected", false, true, 0, nil},
		{"canceled", false, false, 1602, ErrCanceled},
		{"elevation canceled", false, false, 1223, ErrCanceled},
		{"restart required", false, true, 3010, ErrRestart},
		{"installer finished without driver", false, false, 0, ErrUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			checks, installs := 0, 0
			err := ensureInstalled(t.Context(), func() (bool, error) {
				checks++
				if checks == 1 {
					return tt.before, nil
				}
				return tt.after, nil
			}, func(context.Context) error { installs++; return installerResult(tt.result) })
			if !errors.Is(err, tt.want) {
				t.Fatalf("setup: %v, want %v", err, tt.want)
			}
			if (installs == 0) != tt.before || installs > 1 {
				t.Fatalf("installer ran %d times", installs)
			}
			wantChecks := 1
			if !tt.before && tt.result == 0 {
				wantChecks = 2
			}
			if checks != wantChecks {
				t.Fatalf("checked driver %d times, want %d", checks, wantChecks)
			}
		})
	}
}
