// Package updates checks published skill releases and applies explicitly reviewed replacements.
package updates

import (
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"csgclaw/internal/skill/installstate"
	"csgclaw/internal/skill/local"
	"csgclaw/internal/skill/remote"
	"golang.org/x/mod/semver"
)

type Connection struct{ API, Site, Token string }

type CheckOptions struct {
	Preview         bool
	SwitchToRelease bool
}

const SwitchReleaseStrategy = "switch-release"

type Target struct {
	ID      string              `json:"id"`
	Name    string              `json:"name"`
	Version string              `json:"version"`
	State   string              `json:"state"`
	Changes []local.FileChange  `json:"changes,omitempty"`
	Root    string              `json:"-"`
	Record  installstate.Record `json:"-"`
}

type Info struct {
	Name               string    `json:"name"`
	Available          bool      `json:"available"`
	CanSwitchToRelease bool      `json:"canSwitchToRelease,omitempty"`
	Skipped            bool      `json:"skipped,omitempty"`
	LocalVersion       string    `json:"localVersion"`
	LatestVersion      string    `json:"latestVersion"`
	Commit             string    `json:"commit"`
	Changelog          string    `json:"changelog,omitempty"`
	PublishedAt        time.Time `json:"publishedAt"`
	CheckedAt          time.Time `json:"checkedAt"`
	SourceURL          string    `json:"sourceUrl"`
	Targets            []Target  `json:"targets"`
	State              string    `json:"state"`
	Error              string    `json:"error,omitempty"`
	RemotePath         string    `json:"remotePath"`
	// Retain every installation for confirmation checks and applying a pinned release.
	allTargets []Target
}

type Decision struct {
	Name     string `json:"name"`
	Version  string `json:"version"`
	Commit   string `json:"commit"`
	State    string `json:"state"`
	Strategy string `json:"strategy"`
}

type Result struct {
	Name       string `json:"name"`
	TargetID   string `json:"targetId"`
	TargetName string `json:"targetName"`
	Status     string `json:"status"`
	Error      string `json:"error,omitempty"`
}

// RecordErrorCode keeps the same recovery guidance across scans, previews
// and individual targets, including errors wrapped by the installer.
func RecordErrorCode(err error) string {
	if !errors.Is(err, installstate.ErrInvalidRecords) {
		return ""
	}
	if installstate.CanRecoverRecords(err) {
		return "skill_records_invalid"
	}
	return "skill_records_repair_required"
}

// SourcePath only resolves origins belonging to the currently selected Hub.
// A same-name skill or a URL from another environment is never an update source.
func SourcePath(record installstate.Record, site string) (string, error) {
	if record.SourceKind() != installstate.SourceMarket {
		return "", errors.New("skill_update_source_unavailable")
	}
	u, err := url.Parse(record.SourceURL)
	if err != nil {
		return "", err
	}
	base, err := url.Parse(strings.TrimRight(site, "/"))
	if err != nil {
		return "", err
	}
	prefix := strings.TrimRight(base.Path, "/") + "/skills/"
	if !strings.EqualFold(u.Host, base.Host) || u.Scheme != base.Scheme || !strings.HasPrefix(u.Path, prefix) {
		return "", errors.New("skill_update_source_unavailable")
	}
	path := strings.TrimPrefix(u.Path, prefix)
	if record.RemotePath != "" && record.RemotePath != path {
		return "", errors.New("skill_update_source_unavailable")
	}
	path, _, err = remote.NormalizeAgenticHubSkillRequest(path, "")
	return path, err
}

func Check(ctx context.Context, conn Connection, name string, targets []Target, options CheckOptions) (Info, error) {
	info := Info{Name: name, CheckedAt: time.Now().UTC(), Targets: []Target{}}
	if len(targets) == 0 {
		return info, errors.New("skill_update_source_unavailable")
	}
	for i := range targets {
		record, state, err := installstate.Snapshot(targets[i].Root, name)
		if err != nil {
			return info, err
		}
		targets[i].Record, targets[i].State = record, state
		targets[i].Version = record.Version
	}
	info.LocalVersion = targets[0].Version
	info.SourceURL = targets[0].Record.SourceURL
	path, err := SourcePath(targets[0].Record, conn.Site)
	if err != nil {
		return info, err
	}
	info.RemotePath = path
	for _, target := range targets {
		other, err := SourcePath(target.Record, conn.Site)
		if err != nil || other != path {
			return info, errors.New("skill_update_source_unavailable")
		}
	}
	releases, err := remote.GetAgenticHubSkillReleases(ctx, conn.API, conn.Token, path)
	if err != nil {
		return info, err
	}
	release, ok := releases.Latest()
	if !ok {
		return info, nil
	}
	info.LatestVersion, info.Commit, info.Changelog, info.PublishedAt = release.Version, release.Commit, release.Changelog, release.CreatedAt
	info.Skipped = targets[0].Record.SkippedVersion == release.Version+"@"+release.Commit
	for i := range targets {
		target := &targets[i]
		target.Version = installedReleaseVersion(target.Record, releases)
		canSwitch := target.Version == "" && (target.Record.Ref != "" || target.Record.Commit != "") &&
			semver.IsValid("v"+strings.TrimPrefix(release.Version, "v"))
		info.CanSwitchToRelease = info.CanSwitchToRelease || canSwitch
		if (options.SwitchToRelease && canSwitch) || (!options.SwitchToRelease && Newer(release.Version, target.Version)) {
			info.Targets = append(info.Targets, *target)
		}
	}
	info.allTargets = targets
	info.LocalVersion = targets[0].Version
	info.Available = !options.SwitchToRelease && len(info.Targets) > 0 && !info.Skipped
	info.State = stateOf(targets, options.SwitchToRelease)
	if options.Preview && len(info.Targets) > 0 {
		archive, err := remote.FetchAgenticHubSkillArchive(ctx, conn.API, conn.Token, path, release.Commit)
		if err != nil {
			return info, err
		}
		for i := range info.Targets {
			info.Targets[i].Changes, err = local.PreviewArchive(info.Targets[i].Root, name, remote.AgenticHubSkillArchiveName(path), archive)
			if err != nil {
				return info, err
			}
			_, state, err := installstate.Snapshot(info.Targets[i].Root, name)
			if err != nil {
				return info, err
			}
			if state != info.Targets[i].State {
				return info, installstate.ErrInstallationChanged
			}
		}
	}
	return info, nil
}

func installedReleaseVersion(record installstate.Record, releases remote.SkillReleases) string {
	if record.Version != "" {
		return record.Version
	}
	if record.Commit != "" {
		version, _ := releases.VersionForCommit(record.Commit)
		return version
	}
	if version, ok := releases.VersionForCommit(record.Ref); ok {
		return version
	}
	for _, published := range releases.Versions {
		if published.Version == record.Ref && published.Commit != "" {
			return published.Version
		}
	}
	return ""
}

func Newer(latest, current string) bool {
	a, b := "v"+strings.TrimPrefix(latest, "v"), "v"+strings.TrimPrefix(current, "v")
	return semver.IsValid(a) && semver.IsValid(b) && semver.Compare(a, b) > 0
}

func stateOf(targets []Target, switchToRelease bool) string {
	type state struct{ ID, Root, Token, Version string }
	items := make([]state, 0, len(targets))
	for _, target := range targets {
		items = append(items, state{target.ID, target.Root, target.State, target.Version})
	}
	data, _ := json.Marshal(struct {
		Copies          []state
		SwitchToRelease bool
	}{items, switchToRelease})
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// Apply never follows the latest pointer after confirmation. Each target is
// compared again under its installation lock, and partial results stay explicit.
func Apply(ctx context.Context, conn Connection, decision Decision, info Info, withTarget func(Target, func() error) error) ([]Result, error) {
	if decision.State == "" || decision.State != info.State {
		return nil, installstate.ErrInstallationChanged
	}
	if decision.Strategy != "update" && decision.Strategy != "keep-local" && decision.Strategy != SwitchReleaseStrategy {
		return nil, fmt.Errorf("invalid skill update strategy")
	}
	releases, err := remote.GetAgenticHubSkillReleases(ctx, conn.API, conn.Token, info.RemotePath)
	if err != nil {
		return nil, err
	}
	release, err := releases.Find(decision.Version, decision.Commit)
	if err != nil {
		return nil, err
	}
	eligible := info.Targets
	if decision.Strategy == SwitchReleaseStrategy {
		if decision.Version != info.LatestVersion || decision.Commit != info.Commit {
			return nil, errors.New("skill_release_changed")
		}
	} else {
		// Re-evaluate against the reviewed release, since the Hub may have published a later one.
		eligible = make([]Target, 0, len(info.Targets))
		for _, target := range info.allTargets {
			if Newer(release.Version, target.Version) {
				eligible = append(eligible, target)
			}
		}
	}
	if len(eligible) == 0 {
		return nil, errors.New("skill_release_changed")
	}
	if decision.Strategy == "keep-local" {
		target := info.allTargets[0]
		record := target.Record
		record.SkippedVersion = release.Version + "@" + release.Commit
		err = installstate.UpdateChecked(target.Root, info.Name, &record, target.State, nil)
		if err != nil {
			return nil, err
		}
		return []Result{{Name: info.Name, TargetID: target.ID, TargetName: target.Name, Status: "kept"}}, nil
	}
	archive, err := remote.FetchAgenticHubSkillArchive(ctx, conn.API, conn.Token, info.RemotePath, release.Commit)
	if err != nil {
		return nil, err
	}
	results := make([]Result, 0, len(eligible))
	for _, target := range eligible {
		result := Result{Name: info.Name, TargetID: target.ID, TargetName: target.Name, Status: "updated"}
		err := withTarget(target, func() error {
			if err := ctx.Err(); err != nil {
				return err
			}
			record := target.Record
			record.Version, record.Commit, record.Ref, record.RemotePath, record.SkippedVersion = release.Version, release.Commit, release.Commit, info.RemotePath, ""
			_, err := local.InstallArchiveWithOptions(target.Root, remote.AgenticHubSkillArchiveName(info.RemotePath), archive, local.InstallArchiveOptions{Replace: true, Origin: record, ExpectedState: target.State, ExpectedName: info.Name})
			return err
		})
		if err != nil {
			result.Status = "failed"
			result.Error = cmp.Or(RecordErrorCode(err), err.Error())
		}
		results = append(results, result)
	}
	return results, nil
}
