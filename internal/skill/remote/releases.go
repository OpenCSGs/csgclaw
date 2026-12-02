package remote

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	skillHistoryLookupTimeout = 5 * time.Second
	maxSkillHistoryResults    = 512
)

type skillHistoryKey struct{ repository, head, release string }

var skillHistoryResults = struct {
	sync.RWMutex
	entries map[skillHistoryKey]bool
}{entries: make(map[skillHistoryKey]bool)}

// SkillRelease is a published AgenticHub version bound to an immutable commit.
type SkillRelease struct {
	Version   string    `json:"version"`
	Commit    string    `json:"commit"`
	Changelog string    `json:"changelog"`
	CreatedAt time.Time `json:"created_at"`
}

type SkillReleases struct {
	DefaultBranch string         `json:"default_branch"`
	LatestVersion string         `json:"latest_version"`
	Versions      []SkillRelease `json:"versions"`
}

// SkillRevision is the market revision to use for update checks.
// Branch is set when the default branch is ahead of the published release.
type SkillRevision struct {
	SkillRelease
	Branch               string
	UpdatedAt            time.Time
	BranchHistoryUnknown bool
}

func (r SkillReleases) UpdateTarget(ctx context.Context, baseURL, token, remotePath string) (SkillRevision, error) {
	release, published := r.Latest()
	target := SkillRevision{SkillRelease: release}
	if r.DefaultBranch == "" {
		return target, nil
	}
	remotePath, branch, err := NormalizeAgenticHubSkillRequest(remotePath, r.DefaultBranch)
	if err != nil {
		return target, err
	}
	parts := append([]string{"api", "v1", "skills"}, strings.Split(remotePath, "/")...)
	endpoint, err := buildAgenticHubURL(baseURL, append(parts, "last_commit"), false, url.Values{"ref": {branch}})
	if err != nil {
		return target, err
	}
	var response struct {
		Data struct {
			ID          string    `json:"id"`
			CommittedAt time.Time `json:"committer_date"`
		} `json:"data"`
	}
	client := &http.Client{Timeout: agenticHubRequestTimeout}
	err = getAgenticHubJSONWithAccessToken(ctx, client, endpoint, token, &response)
	if errors.Is(err, errCatalogNotFound) && published {
		target.BranchHistoryUnknown = true
		return target, nil
	}
	if err != nil {
		return target, err
	}
	head := response.Data
	if !validSkillCommit(head.ID) {
		return target, errors.New("invalid AgenticHub skill commit")
	}
	if published {
		if head.ID == release.Commit {
			return target, nil
		}
		historyCtx, cancel := context.WithTimeout(ctx, skillHistoryLookupTimeout)
		containsRelease, err := skillHistoryContains(historyCtx, client, baseURL, token, append(parts, "commits"), head.ID, release.Commit)
		cancel()
		if errors.Is(err, errCatalogNotFound) || (errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil) {
			target.BranchHistoryUnknown = true
			return target, nil
		}
		if err != nil || !containsRelease {
			return target, err
		}
	}
	return SkillRevision{SkillRelease: SkillRelease{Commit: head.ID}, Branch: branch, UpdatedAt: head.CommittedAt}, nil
}

func skillHistoryContains(ctx context.Context, client *http.Client, baseURL, token string, parts []string, head, ancestor string) (bool, error) {
	endpoint, err := buildAgenticHubURL(baseURL, parts, false, nil)
	if err != nil {
		return false, err
	}
	key := skillHistoryKey{repository: endpoint, head: head, release: ancestor}
	skillHistoryResults.RLock()
	contains, found := skillHistoryResults.entries[key]
	skillHistoryResults.RUnlock()
	if found {
		return contains, nil
	}

	contains, err = scanSkillHistory(ctx, client, endpoint, token, head, ancestor)
	if err != nil {
		return false, err
	}
	// A finished walk establishes ancestry for the immutable commit pair.
	skillHistoryResults.Lock()
	if _, exists := skillHistoryResults.entries[key]; !exists && len(skillHistoryResults.entries) == maxSkillHistoryResults {
		for old := range skillHistoryResults.entries {
			delete(skillHistoryResults.entries, old)
			break
		}
	}
	skillHistoryResults.entries[key] = contains
	skillHistoryResults.Unlock()
	return contains, nil
}

// Pin every history page to the same HEAD so concurrent pushes cannot shift the results.
func scanSkillHistory(ctx context.Context, client *http.Client, endpoint, token, head, ancestor string) (bool, error) {
	query := url.Values{"ref": {head}, "per": {"100"}}
	for page := 1; ; page++ {
		query.Set("page", strconv.Itoa(page))
		var response struct {
			Data struct {
				Commits []struct {
					ID string `json:"id"`
				} `json:"commits"`
				PageCount int `json:"page_count"`
			} `json:"data"`
		}
		if err := getAgenticHubJSONWithAccessToken(ctx, client, endpoint+"?"+query.Encode(), token, &response); err != nil {
			return false, err
		}
		for _, commit := range response.Data.Commits {
			if commit.ID == ancestor {
				return true, nil
			}
		}
		if page >= response.Data.PageCount {
			return false, nil
		}
	}
}

func validSkillCommit(value string) bool {
	if len(value) != 40 && len(value) != 64 {
		return false
	}
	_, err := hex.DecodeString(value)
	return err == nil && strings.Trim(value, "0") != ""
}

// ResolveSkillRelease uses the release commit when available, and preserves
// branch-based installs on sites without release metadata.
func ResolveSkillRelease(ctx context.Context, baseURL, token, path, requested string) (version, commit, ref string, err error) {
	_, ref, err = NormalizeAgenticHubSkillRequest(path, requested)
	if err != nil {
		return
	}
	releases, err := GetAgenticHubSkillReleases(ctx, baseURL, token, path)
	if err != nil {
		if errors.Is(err, errCatalogNotFound) {
			return "", "", ref, nil
		}
		return "", "", "", err
	}
	if r, ok := releases.Latest(); ok && (requested == "" || requested == "main" || requested == releases.DefaultBranch || requested == r.Commit) {
		version, commit, ref = r.Version, r.Commit, r.Commit
	}
	for _, r := range releases.Versions {
		if r.Version == requested || r.Commit == requested {
			version, commit, ref = r.Version, r.Commit, r.Commit
			break
		}
	}
	return
}

func GetAgenticHubSkillReleases(ctx context.Context, baseURL, token, remotePath string) (SkillReleases, error) {
	remotePath, _, err := NormalizeAgenticHubSkillRequest(remotePath, "")
	if err != nil {
		return SkillReleases{}, err
	}
	parts := append([]string{"api", "v1", "skills"}, strings.Split(remotePath, "/")...)
	endpoint, err := buildAgenticHubURL(baseURL, parts, false, nil)
	if err != nil {
		return SkillReleases{}, err
	}
	var response struct {
		Data SkillReleases `json:"data"`
	}
	err = getAgenticHubJSONWithAccessToken(ctx, &http.Client{Timeout: agenticHubRequestTimeout}, endpoint, token, &response)
	return response.Data, err
}

func (r SkillReleases) Latest() (SkillRelease, bool) {
	if r.LatestVersion == "" {
		return SkillRelease{}, false
	}
	for _, version := range r.Versions {
		if version.Version == r.LatestVersion && version.Commit != "" {
			return version, true
		}
	}
	return SkillRelease{}, false
}

// VersionForCommit identifies a published installation even if SKILL.md has no version.
func (r SkillReleases) VersionForCommit(commit string) (string, bool) {
	if commit == "" {
		return "", false
	}
	if latest, ok := r.Latest(); ok && latest.Commit == commit {
		return latest.Version, true
	}
	var matched *SkillRelease
	for _, item := range r.Versions {
		if item.Commit == commit && item.Version != "" && (matched == nil || item.CreatedAt.After(matched.CreatedAt)) {
			version := item
			matched = &version
		}
	}
	if matched == nil {
		return "", false
	}
	return matched.Version, true
}

func (r SkillReleases) Find(version, commit string) (SkillRelease, error) {
	for _, item := range r.Versions {
		if item.Version == version && item.Commit == commit && commit != "" {
			return item, nil
		}
	}
	return SkillRelease{}, fmt.Errorf("skill_release_changed")
}
