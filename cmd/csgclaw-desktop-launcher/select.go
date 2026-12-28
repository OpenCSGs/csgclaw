package main

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	// Squirrel may flatten prerelease identifiers (beta9) or keep dots
	// (beta.9). Accept both forms and validate the normalized version later.
	squirrelDirectoryPattern = regexp.MustCompile(`(?i)^app-((?:0|[1-9]\d*)\.(?:0|[1-9]\d*)\.(?:0|[1-9]\d*)(?:-[0-9a-z-]+(?:\.[0-9a-z-]+)*)?)$`)
	semanticVersionPattern   = regexp.MustCompile(`(?i)^(0|[1-9]\d*)\.(0|[1-9]\d*)\.(0|[1-9]\d*)(?:-([0-9a-z-]+(?:\.[0-9a-z-]+)*))?$`)
)

type semanticVersion struct {
	major      uint64
	minor      uint64
	patch      uint64
	prerelease []string
}

func squirrelVersion(directory string) (string, bool) {
	match := squirrelDirectoryPattern.FindStringSubmatch(directory)
	if len(match) != 2 {
		return "", false
	}
	return match[1], true
}

// normalizeSemanticVersion inserts identifier boundaries into Squirrel's
// flattened prereleases. Squirrel may drop dots from beta.9 -> beta9 or
// beta.9-2 -> beta9-2; splitting hyphenated parts and letter/digit
// transitions keeps numeric runs as separate SemVer identifiers.
func normalizeSemanticVersion(version string) string {
	version = strings.ToLower(strings.TrimSpace(version))
	core, prerelease, ok := strings.Cut(version, "-")
	if !ok || prerelease == "" {
		return version
	}
	normalized := normalizePrerelease(prerelease)
	if normalized == "" {
		return version
	}
	return core + "-" + normalized
}

func normalizePrerelease(prerelease string) string {
	var identifiers []string
	var current strings.Builder
	flush := func() {
		if current.Len() > 0 {
			identifiers = append(identifiers, current.String())
			current.Reset()
		}
	}
	havePrevious := false
	previousDigit := false
	for _, character := range strings.ToLower(prerelease) {
		if character == '.' || character == '-' {
			flush()
			havePrevious = false
			continue
		}
		isLetter := character >= 'a' && character <= 'z'
		isDigit := character >= '0' && character <= '9'
		if !isLetter && !isDigit {
			flush()
			current.WriteRune(character)
			havePrevious = false
			continue
		}
		if havePrevious && isDigit != previousDigit {
			flush()
		}
		current.WriteRune(character)
		previousDigit = isDigit
		havePrevious = true
	}
	flush()
	return strings.Join(identifiers, ".")
}

func parseSemanticVersion(version string) (semanticVersion, error) {
	match := semanticVersionPattern.FindStringSubmatch(version)
	if len(match) != 5 {
		return semanticVersion{}, fmt.Errorf("invalid semantic version %q", version)
	}
	major, err := strconv.ParseUint(match[1], 10, 64)
	if err != nil {
		return semanticVersion{}, fmt.Errorf("invalid semantic version %q: %w", version, err)
	}
	minor, err := strconv.ParseUint(match[2], 10, 64)
	if err != nil {
		return semanticVersion{}, fmt.Errorf("invalid semantic version %q: %w", version, err)
	}
	patch, err := strconv.ParseUint(match[3], 10, 64)
	if err != nil {
		return semanticVersion{}, fmt.Errorf("invalid semantic version %q: %w", version, err)
	}
	var prerelease []string
	if match[4] != "" {
		prerelease = strings.Split(match[4], ".")
	}
	return semanticVersion{major: major, minor: minor, patch: patch, prerelease: prerelease}, nil
}

func compareSemanticVersions(left, right string) (int, error) {
	leftVersion, err := parseSemanticVersion(normalizeSemanticVersion(left))
	if err != nil {
		return 0, err
	}
	rightVersion, err := parseSemanticVersion(normalizeSemanticVersion(right))
	if err != nil {
		return 0, err
	}
	for _, pair := range [][2]uint64{
		{leftVersion.major, rightVersion.major},
		{leftVersion.minor, rightVersion.minor},
		{leftVersion.patch, rightVersion.patch},
	} {
		if pair[0] != pair[1] {
			if pair[0] < pair[1] {
				return -1, nil
			}
			return 1, nil
		}
	}
	return comparePrerelease(leftVersion.prerelease, rightVersion.prerelease), nil
}

func comparePrerelease(left, right []string) int {
	if len(left) == 0 || len(right) == 0 {
		switch {
		case len(left) == len(right):
			return 0
		case len(left) == 0:
			return 1
		default:
			return -1
		}
	}
	limit := len(left)
	if len(right) < limit {
		limit = len(right)
	}
	for index := 0; index < limit; index++ {
		if comparison := comparePrereleaseIdentifier(left[index], right[index]); comparison != 0 {
			return comparison
		}
	}
	switch {
	case len(left) == len(right):
		return 0
	case len(left) < len(right):
		return -1
	default:
		return 1
	}
}

func comparePrereleaseIdentifier(left, right string) int {
	if left == right {
		return 0
	}
	leftNumber, leftErr := strconv.ParseUint(left, 10, 64)
	rightNumber, rightErr := strconv.ParseUint(right, 10, 64)
	if leftErr == nil && rightErr == nil {
		if leftNumber < rightNumber {
			return -1
		}
		if leftNumber > rightNumber {
			return 1
		}
		return 0
	}
	if leftErr == nil {
		return -1
	}
	if rightErr == nil {
		return 1
	}
	if left < right {
		return -1
	}
	return 1
}

func findLatestAppDir(root, executableName string) (string, error) {
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", fmt.Errorf("read installation directory %s: %w", root, err)
	}
	var bestDirectory, bestVersion string
	var fallbackDirectory string
	var fallbackModTime time.Time
	var skipped []string
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		version, ok := squirrelVersion(entry.Name())
		if !ok {
			continue
		}
		directory := filepath.Join(root, entry.Name())
		if reason := incompleteAppDirReason(directory, executableName); reason != "" {
			if len(skipped) < 3 {
				skipped = append(skipped, fmt.Sprintf("%s (%s)", entry.Name(), reason))
			}
			continue
		}
		if _, err := parseSemanticVersion(normalizeSemanticVersion(version)); err != nil {
			// A complete directory with an unusual version must not be hidden
			// when it is the only runnable installation. Keep the most recent
			// complete directory as a last-resort fallback.
			if info, infoErr := entry.Info(); infoErr == nil {
				if fallbackDirectory == "" || info.ModTime().After(fallbackModTime) {
					fallbackDirectory = directory
					fallbackModTime = info.ModTime()
				}
			} else if fallbackDirectory == "" {
				fallbackDirectory = directory
			}
			continue
		}
		if bestDirectory == "" {
			bestDirectory, bestVersion = directory, version
			continue
		}
		comparison, err := compareSemanticVersions(version, bestVersion)
		if err != nil {
			continue
		}
		if comparison > 0 ||
			(comparison == 0 && strings.ToLower(version) > strings.ToLower(bestVersion)) {
			bestDirectory, bestVersion = directory, version
		}
	}
	if bestDirectory != "" {
		return bestDirectory, nil
	}
	if fallbackDirectory != "" {
		return fallbackDirectory, nil
	}
	if len(skipped) > 0 {
		return "", fmt.Errorf("no complete CSGClaw application directory found in %s: %s", root, strings.Join(skipped, ", "))
	}
	return "", fmt.Errorf("no CSGClaw application directory found in %s", root)
}

func hasApplicationPayload(directory string) bool {
	return isRegularFile(filepath.Join(directory, "resources", "app.asar"))
}

func incompleteAppDirReason(directory, executableName string) string {
	for _, marker := range []string{".dead", ".not-finished"} {
		if _, err := os.Lstat(filepath.Join(directory, marker)); err == nil {
			return "contains " + marker
		}
	}
	if !isRegularFile(filepath.Join(directory, executableName)) {
		return "missing " + executableName
	}
	if !hasApplicationPayload(directory) {
		return "missing resources/app.asar"
	}
	return ""
}

func isRegularFile(filePath string) bool {
	info, err := os.Lstat(filePath)
	return err == nil && info.Mode().IsRegular()
}
