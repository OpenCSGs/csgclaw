package api

import (
	"os"
	"path/filepath"
	"testing"

	"csgclaw/internal/scheduledtask"
)

func TestResolveScheduleTimeZone(t *testing.T) {
	root := t.TempDir()
	zonePath := filepath.Join(root, "zoneinfo", "Asia", "Shanghai")
	if err := os.MkdirAll(filepath.Dir(zonePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(zonePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	opaquePath := filepath.Join(root, "localtime")
	if err := os.WriteFile(opaquePath, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, localName, tz, path string
		configured                bool
		want                      string
	}{
		{name: "named Go location", localName: "America/New_York", want: "America/New_York"},
		{name: "named TZ override", localName: "Local", tz: ":America/New_York", path: zonePath, configured: true, want: "America/New_York"},
		{name: "empty TZ means UTC", localName: "Local", path: zonePath, configured: true, want: "UTC"},
		{name: "system zoneinfo", localName: "Local", path: zonePath, want: "Asia/Shanghai"},
		{name: "absolute TZ override", localName: "Local", tz: ":" + zonePath, configured: true, want: "Asia/Shanghai"},
		{name: "unidentified local file", localName: "Local", path: opaquePath},
		{name: "invalid override does not inherit system zone", localName: "Local", tz: "Invalid/Zone", path: zonePath, configured: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := resolveScheduleTimeZone(tc.localName, tc.tz, tc.configured, tc.path); got != tc.want {
				t.Errorf("resolveScheduleTimeZone() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAPIScheduleDetailNamesLegacyLocalTimeZone(t *testing.T) {
	for _, tc := range []struct {
		stored, serverZone, want string
	}{
		{stored: "Local", serverZone: "Asia/Shanghai", want: "Asia/Shanghai"},
		{serverZone: "Asia/Shanghai", want: "Asia/Shanghai"},
		{stored: "America/New_York", serverZone: "Asia/Shanghai", want: "America/New_York"},
		{stored: "Local", want: "Local"},
	} {
		detail := &scheduledtask.ScheduleDetail{TimeZone: tc.stored, Clock: "09:00"}
		got := apiScheduleDetail(detail, tc.serverZone)
		if got.TimeZone != tc.want || got.Clock != detail.Clock || detail.TimeZone != tc.stored {
			t.Errorf("apiScheduleDetail(%+v, %q) = %+v, want zone %q and original unchanged", detail, tc.serverZone, got, tc.want)
		}
	}
}
