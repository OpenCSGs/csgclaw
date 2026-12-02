package api

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"csgclaw/internal/scheduledtask"
)

// Both Go and the browser can use a named zone, but only Go interprets Local
// as the scheduler's local time. Leave the identifier empty when the server's
// timezone data does not identify a named zone.
var serverScheduleTimeZone = sync.OnceValue(func() string {
	tz, configured := os.LookupEnv("TZ")
	return resolveScheduleTimeZone(time.Local.String(), tz, configured, "/etc/localtime")
})

func resolveScheduleTimeZone(localName, tz string, configured bool, localtimePath string) string {
	if name := namedScheduleTimeZone(localName); name != "" {
		return name
	}
	if configured {
		if tz == "" {
			return "UTC"
		}
		tz = strings.TrimPrefix(tz, ":")
		if !filepath.IsAbs(tz) {
			return namedScheduleTimeZone(tz)
		}
		localtimePath = tz
	}
	target, err := filepath.EvalSymlinks(localtimePath)
	if err != nil {
		return ""
	}
	_, name, ok := strings.Cut(filepath.ToSlash(target), "/zoneinfo/")
	if !ok {
		return ""
	}
	return namedScheduleTimeZone(strings.TrimPrefix(name, "posix/"))
}

func namedScheduleTimeZone(name string) string {
	// These values can resolve on the server but are not browser time zones.
	switch name {
	case "", "Local", "localtime", "posixrules":
		return ""
	}
	if filepath.IsAbs(name) || strings.HasPrefix(name, "right/") || strings.HasPrefix(name, "posix/") {
		return ""
	}
	if _, err := time.LoadLocation(name); err != nil {
		return ""
	}
	return name
}

func apiScheduleDetail(detail *scheduledtask.ScheduleDetail, serverZone string) *scheduledtask.ScheduleDetail {
	if detail == nil || serverZone == "" || (detail.TimeZone != "" && detail.TimeZone != "Local") {
		return detail
	}
	resolved := *detail
	resolved.TimeZone = serverZone
	return &resolved
}
