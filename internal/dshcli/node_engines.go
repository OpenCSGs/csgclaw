package dshcli

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// DefaultNodeEnginesRange mirrors the engines.node requirement declared by the
// bundled DSH release. It is used when npm cannot report the requirement of the
// target package (offline registry, missing npm, malformed metadata).
const DefaultNodeEnginesRange = ">=24.9.0"

const nodeEnginesViewTimeout = 60 * time.Second

type nodeVersion struct {
	Major int
	Minor int
	Patch int
}

func (v nodeVersion) String() string {
	return fmt.Sprintf("%d.%d.%d", v.Major, v.Minor, v.Patch)
}

// parseNodeVersion parses a concrete Node.js version such as "v24.9.0" or
// "24.9.0-rc.1" (prerelease and build metadata are ignored).
func parseNodeVersion(raw string) (nodeVersion, bool) {
	version, set, err := parsePartialNodeVersion(raw)
	if err != nil {
		return nodeVersion{}, false
	}
	if !set[0] {
		return nodeVersion{}, false
	}
	return version, true
}

func compareNodeVersion(a, b nodeVersion) int {
	if a.Major != b.Major {
		return compareInt(a.Major, b.Major)
	}
	if a.Minor != b.Minor {
		return compareInt(a.Minor, b.Minor)
	}
	return compareInt(a.Patch, b.Patch)
}

func compareInt(a, b int) int {
	switch {
	case a < b:
		return -1
	case a > b:
		return 1
	default:
		return 0
	}
}

type nodeComparator struct {
	op      string
	version nodeVersion
}

func (c nodeComparator) allows(version nodeVersion) bool {
	comparison := compareNodeVersion(version, c.version)
	switch c.op {
	case ">":
		return comparison > 0
	case ">=":
		return comparison >= 0
	case "<":
		return comparison < 0
	case "<=":
		return comparison <= 0
	case "=":
		return comparison == 0
	default:
		return false
	}
}

type nodeRange struct {
	raw  string
	sets [][]nodeComparator
}

func (r nodeRange) String() string {
	if strings.TrimSpace(r.raw) == "" {
		return "any Node.js version"
	}
	return r.raw
}

func (r nodeRange) allowsVersion(raw string) bool {
	version, ok := parseNodeVersion(raw)
	if !ok {
		return false
	}
	return r.allows(version)
}

func (r nodeRange) allows(version nodeVersion) bool {
	if len(r.sets) == 0 {
		return false
	}
	for _, set := range r.sets {
		satisfied := true
		for _, comparator := range set {
			if !comparator.allows(version) {
				satisfied = false
				break
			}
		}
		if satisfied {
			return true
		}
	}
	return false
}

// parseNodeRange parses the subset of the npm semver range grammar that shows
// up in package.json engines.node fields: comparison operators, exact, caret,
// tilde and wildcard versions, space separated AND and "||" separated OR
// alternatives. Hyphen ranges, prerelease ordering and build metadata are not
// supported; a range that cannot be parsed is reported as an error so callers
// fail closed instead of accepting an unknown Node.js runtime.
func parseNodeRange(raw string) (nodeRange, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nodeRange{}, fmt.Errorf("empty node engines range")
	}
	alternatives := strings.Split(raw, "||")
	sets := make([][]nodeComparator, 0, len(alternatives))
	for _, alternative := range alternatives {
		alternative = strings.TrimSpace(alternative)
		if alternative == "" {
			continue
		}
		set, err := parseNodeComparatorSet(alternative)
		if err != nil {
			return nodeRange{}, err
		}
		sets = append(sets, set)
	}
	if len(sets) == 0 {
		return nodeRange{}, fmt.Errorf("empty node engines range")
	}
	return nodeRange{raw: raw, sets: sets}, nil
}

func parseNodeComparatorSet(raw string) ([]nodeComparator, error) {
	tokens := splitNodeRangeTokens(raw)
	comparators := make([]nodeComparator, 0, len(tokens))
	for _, token := range tokens {
		parsed, err := parseNodeComparatorToken(token)
		if err != nil {
			return nil, err
		}
		comparators = append(comparators, parsed...)
	}
	return comparators, nil
}

func splitNodeRangeTokens(raw string) []string {
	raw = strings.ReplaceAll(raw, ",", " ")
	fields := strings.Fields(raw)
	tokens := make([]string, 0, len(fields))
	for index := 0; index < len(fields); index++ {
		field := fields[index]
		if isNodeRangeOperator(field) && index+1 < len(fields) {
			tokens = append(tokens, field+fields[index+1])
			index++
			continue
		}
		tokens = append(tokens, field)
	}
	return tokens
}

func isNodeRangeOperator(value string) bool {
	switch value {
	case ">", ">=", "<", "<=", "=", "^", "~":
		return true
	default:
		return false
	}
}

func parseNodeComparatorToken(token string) ([]nodeComparator, error) {
	token = strings.TrimSpace(token)
	if token == "" {
		return nil, nil
	}
	op := ""
	for _, candidate := range []string{">=", "<=", "^", "~", ">", "<", "="} {
		if strings.HasPrefix(token, candidate) {
			op = candidate
			token = strings.TrimSpace(strings.TrimPrefix(token, candidate))
			break
		}
	}
	version, set, err := parsePartialNodeVersion(token)
	if err != nil {
		return nil, err
	}
	switch op {
	case "", "=":
		if set[0] && set[1] && set[2] {
			return []nodeComparator{{op: ">=", version: version}, {op: "<=", version: version}}, nil
		}
		lower, upper, err := nodeWildcardBounds(version, set)
		if err != nil {
			return nil, err
		}
		return []nodeComparator{{op: ">=", version: lower}, {op: "<", version: upper}}, nil
	case "~":
		lower, upper := nodeTildeBounds(version, set)
		return []nodeComparator{{op: ">=", version: lower}, {op: "<", version: upper}}, nil
	case "^":
		lower, upper := nodeCaretBounds(version, set)
		return []nodeComparator{{op: ">=", version: lower}, {op: "<", version: upper}}, nil
	default:
		return []nodeComparator{{op: op, version: version}}, nil
	}
}

func parsePartialNodeVersion(raw string) (nodeVersion, [3]bool, error) {
	var version nodeVersion
	var set [3]bool
	raw = strings.ToLower(strings.TrimSpace(raw))
	raw = strings.TrimPrefix(raw, "v")
	if index := strings.IndexAny(raw, "-+"); index >= 0 {
		raw = raw[:index]
	}
	if raw == "" {
		return version, set, fmt.Errorf("empty node version")
	}
	parts := strings.Split(raw, ".")
	if len(parts) > 3 {
		return version, set, fmt.Errorf("invalid node version %q", raw)
	}
	for index, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" || part == "*" || part == "x" || part == "X" {
			break
		}
		number, err := strconv.Atoi(part)
		if err != nil || number < 0 {
			return version, set, fmt.Errorf("invalid node version %q", raw)
		}
		switch index {
		case 0:
			version.Major = number
		case 1:
			version.Minor = number
		default:
			version.Patch = number
		}
		set[index] = true
	}
	return version, set, nil
}

func nodeWildcardBounds(version nodeVersion, set [3]bool) (nodeVersion, nodeVersion, error) {
	lower := nodeVersion{Major: version.Major, Minor: version.Minor, Patch: version.Patch}
	if !set[0] {
		return nodeVersion{}, nodeVersion{}, fmt.Errorf("node range needs a major version")
	}
	var upper nodeVersion
	switch {
	case !set[1]:
		upper = nodeVersion{Major: version.Major + 1}
	case !set[2]:
		upper = nodeVersion{Major: version.Major, Minor: version.Minor + 1}
	default:
		upper = nodeVersion{Major: version.Major, Minor: version.Minor, Patch: version.Patch + 1}
	}
	return lower, upper, nil
}

func nodeTildeBounds(version nodeVersion, set [3]bool) (nodeVersion, nodeVersion) {
	lower := nodeVersion{Major: version.Major, Minor: version.Minor, Patch: version.Patch}
	var upper nodeVersion
	if set[1] {
		upper = nodeVersion{Major: version.Major, Minor: version.Minor + 1}
	} else {
		upper = nodeVersion{Major: version.Major + 1}
	}
	return lower, upper
}

func nodeCaretBounds(version nodeVersion, set [3]bool) (nodeVersion, nodeVersion) {
	lower := nodeVersion{Major: version.Major, Minor: version.Minor, Patch: version.Patch}
	var upper nodeVersion
	switch {
	case version.Major > 0 || !set[1]:
		upper = nodeVersion{Major: version.Major + 1}
	case version.Minor > 0 || !set[2]:
		upper = nodeVersion{Major: version.Major, Minor: version.Minor + 1}
	default:
		upper = nodeVersion{Major: version.Major, Minor: version.Minor, Patch: version.Patch + 1}
	}
	return lower, upper
}

// parseNodeEnginesJSON extracts the engines.node value from the output of
// "npm view <pkg> engines --json".
func parseNodeEnginesJSON(raw []byte) (string, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "", nil
	}
	if trimmed[0] == '"' {
		var value string
		if err := json.Unmarshal(trimmed, &value); err != nil {
			return "", err
		}
		return strings.TrimSpace(value), nil
	}
	var payload struct {
		Node string `json:"node"`
	}
	if err := json.Unmarshal(trimmed, &payload); err != nil {
		return "", err
	}
	return strings.TrimSpace(payload.Node), nil
}

// resolveNodeEnginesRange returns the Node.js requirement declared by the
// target package. When npm is available the requirement always comes from the
// registry: a failed lookup is a hard error, because silently accepting a
// looser default is exactly how an installer ends up choosing a Node.js the
// package cannot run on.
//
// Only a machine without npm at all falls back to DefaultNodeEnginesRange: the
// managed Node.js download supplies npm, and the chosen release is validated
// against the fallback range before it is activated.
func (i Installer) resolveNodeEnginesRange(ctx context.Context, packageName, registry string) (nodeRange, error) {
	npmPath, err := i.lookPath("npm")
	if err != nil {
		spec, parseErr := parseNodeRange(DefaultNodeEnginesRange)
		if parseErr != nil {
			return nodeRange{}, fmt.Errorf("%w: cannot parse bundled engines.node %q: %v", ErrNodeUnsupported, DefaultNodeEnginesRange, parseErr)
		}
		return spec, nil
	}
	if strings.TrimSpace(registry) == "" {
		return nodeRange{}, fmt.Errorf("%w: cannot read engines.node for %s: npm registry is not configured", ErrNodeUnsupported, packageName)
	}
	viewCtx, cancel := context.WithTimeout(ctx, nodeEnginesViewTimeout)
	output, viewErr := i.run(viewCtx, npmPath, "view", packageName, "engines", "--json", "--registry="+registry)
	cancel()
	if viewErr != nil {
		return nodeRange{}, fmt.Errorf("%w: cannot read engines.node for %s: npm view failed: %v%s", ErrNodeUnsupported, packageName, viewErr, commandOutputSuffix(output))
	}
	value, parseErr := parseNodeEnginesJSON(output)
	if parseErr != nil {
		return nodeRange{}, fmt.Errorf("%w: cannot parse engines.node for %s: %v", ErrNodeUnsupported, packageName, parseErr)
	}
	if value == "" {
		return nodeRange{}, fmt.Errorf("%w: %s does not declare engines.node, so the required Node.js version is unknown", ErrNodeUnsupported, packageName)
	}
	spec, err := parseNodeRange(value)
	if err != nil {
		return nodeRange{}, fmt.Errorf("%w: cannot parse engines.node %q for %s: %v", ErrNodeUnsupported, value, packageName, err)
	}
	return spec, nil
}

// majors returns the distinct major versions mentioned by the range's lower
// bounds, ordered from newest to oldest. Upper bounds are ignored: the "<25.0.0"
// half of "^24.22.3" must not make the installer probe the v25 release line.
func (r nodeRange) majors() []int {
	seen := map[int]bool{}
	var majors []int
	for _, set := range r.sets {
		for _, comparator := range set {
			if comparator.op != ">=" && comparator.op != ">" && comparator.op != "=" {
				continue
			}
			major := comparator.version.Major
			if major == 0 && !comparator.versionSet() {
				continue
			}
			if !seen[major] {
				seen[major] = true
				majors = append(majors, major)
			}
		}
	}
	sort.Sort(sort.Reverse(sort.IntSlice(majors)))
	return majors
}

func (c nodeComparator) versionSet() bool {
	return c.version.Major != 0 || c.version.Minor != 0 || c.version.Patch != 0
}

func (i Installer) lookPath(name string) (string, error) {
	if i.LookPath != nil {
		return i.LookPath(name)
	}
	return exec.LookPath(name)
}

// nodeRangeRequirement returns the resolved engines range, or the bundled DSH
// default when the installer was constructed without a registry lookup (for
// example by tests that call the managed Node.js helpers directly).
func (i Installer) nodeRangeRequirement() nodeRange {
	if len(i.nodeRequirements.sets) > 0 {
		return i.nodeRequirements
	}
	if spec, err := parseNodeRange(DefaultNodeEnginesRange); err == nil {
		return spec
	}
	return nodeRange{}
}
