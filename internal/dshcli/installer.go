package dshcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
)

const (
	DefaultRegistry   = "https://registry.npmmirror.com"
	DefaultVersion    = "0.2.2-rc.5"
	DefaultPackage    = "@deepseek-ai/dsh@" + DefaultVersion
	InstallRootEnv    = "CSGCLAW_DSH_INSTALL_ROOT"
	InstallPackageEnv = "CSGCLAW_DSH_PACKAGE"

	InstallStageChecking    = "checking_environment"
	InstallStageNode        = "installing_node"
	InstallStageInstalling  = "installing_packages"
	InstallStageLinking     = "creating_launcher"
	InstallStageVerifying   = "verifying_installation"
	InstallStageConfiguring = "configuring_path"
	InstallStageCompleted   = "completed"
)

var (
	ErrNodeNotFound       = errors.New("Node.js is required to install DSH")
	ErrNodeUnsupported    = errors.New("Node.js version is unsupported by DSH")
	ErrNPMNotFound        = errors.New("npm is required to install DSH")
	ErrNodeInstallFailed  = errors.New("managed Node.js installation failed")
	ErrInstallFailed      = errors.New("DSH installation failed")
	ErrVerificationFailed = errors.New("DSH installation verification failed")
	ErrPathConflict       = errors.New("PATH resolves a different DSH installation")
)

type InstallProgress struct {
	Stage         string
	ActivityCount int
}

type ProgressReporter func(InstallProgress)

// Installer installs DSH into the current user's home directory. It deliberately
// avoids npm's system-wide prefix so installation never requires sudo.
type Installer struct {
	LookPath           func(string) (string, error)
	Run                CommandRunner
	UserHomeDir        func() (string, error)
	HTTPClient         HTTPDoer
	InstallManagedNode ManagedNodeInstaller
	NodeReleaseURL     string
	GOOS               string
	GOARCH             string

	// nodeRequirements is the engines.node range of the package being installed.
	// It is resolved once per installation and reused while validating runtimes.
	nodeRequirements nodeRange
}

func (i Installer) Install(ctx context.Context) (Info, error) {
	return i.InstallWithProgress(ctx, nil)
}

func (i Installer) InstallWithProgress(ctx context.Context, report ProgressReporter) (Info, error) {
	reportProgress(report, InstallStageChecking, 0)
	homeDir := i.UserHomeDir
	if homeDir == nil {
		homeDir = os.UserHomeDir
	}
	home, err := homeDir()
	if err != nil {
		return Info{}, fmt.Errorf("%w: resolve user home directory: %v", ErrInstallFailed, err)
	}
	home = strings.TrimSpace(home)
	if home == "" {
		return Info{}, fmt.Errorf("%w: user home directory is empty", ErrInstallFailed)
	}
	installRoot := strings.TrimSpace(os.Getenv(InstallRootEnv))
	if installRoot == "" {
		installRoot = filepath.Join(home, ".local", "share", "deepseek-harness")
	}
	if err := os.MkdirAll(installRoot, 0o755); err != nil {
		return Info{}, fmt.Errorf("%w: prepare install directory: %v", ErrInstallFailed, err)
	}
	packageName := strings.TrimSpace(os.Getenv(InstallPackageEnv))
	if packageName == "" {
		packageName = DefaultPackage
	}
	registry := strings.TrimSpace(os.Getenv("NPM_CONFIG_REGISTRY"))
	if registry == "" {
		registry = DefaultRegistry
	}
	nodeRequirements, err := i.resolveNodeEnginesRange(ctx, packageName, registry)
	if err != nil {
		return Info{}, err
	}
	i.nodeRequirements = nodeRequirements
	nodeRuntime, err := i.resolveNodeRuntime(ctx, installRoot, report, nodeRequirements)
	if err != nil {
		return Info{}, err
	}

	reportProgress(report, InstallStageInstalling, 0)
	npmPath, npmPrefix := nodeRuntime.npmCommand()
	// Revalidate registry metadata so a stale cached version list cannot hide
	// the pinned release, even if the user's npm config prefers offline data.
	npmArgs := append(npmPrefix,
		"install",
		"-g",
		"--prefix="+installRoot,
		"--registry="+registry,
		"--loglevel=http",
		"--no-progress",
		"--no-audit",
		"--no-fund",
		"--prefer-offline=false",
		"--prefer-online",
		packageName,
	)
	out, err := i.runNPM(
		ctx,
		npmPath,
		nodeRuntime.BinDir,
		report,
		npmArgs...,
	)
	if err != nil {
		return Info{}, fmt.Errorf("%w: npm: %v%s", ErrInstallFailed, err, commandOutputSuffix(out))
	}

	goos := i.resolvedGOOS()
	actualPath := filepath.Join(installRoot, "bin", BinaryName)
	launcherPath := filepath.Join(home, ".local", "bin", BinaryName)
	if goos == "windows" {
		actualPath = filepath.Join(installRoot, "dsh.cmd")
		launcherPath = filepath.Join(home, ".local", "bin", "dsh.cmd")
	}
	reportProgress(report, InstallStageLinking, 0)
	if _, err := validateExecutable(actualPath); err != nil {
		return Info{}, fmt.Errorf("%w: %v", ErrVerificationFailed, err)
	}
	if err := createLauncher(actualPath, launcherPath, nodeRuntime.BinDir, goos); err != nil {
		return Info{}, err
	}
	reportProgress(report, InstallStageVerifying, 0)
	versionOut, err := i.run(ctx, launcherPath, "--version")
	if err != nil {
		return Info{}, fmt.Errorf("%w: run dsh --version: %v%s", ErrVerificationFailed, err, commandOutputSuffix(versionOut))
	}
	version, _ := ParseVersion(string(versionOut))
	// Agents resolve DSH through PATH first, so verifying the freshly created
	// launcher alone can report success while another installation keeps winning.
	if err := i.verifyActiveLauncher(ctx, launcherPath, version); err != nil {
		return Info{}, err
	}
	reportProgress(report, InstallStageConfiguring, 0)
	// The managed launcher is resolved directly by CSGClaw, so a read-only shell
	// profile must not turn a verified installation into a failure.
	_ = persistLauncherPath(home, goos)
	reportProgress(report, InstallStageCompleted, 0)
	return Info{Path: launcherPath, Version: version}, nil
}

// verifyActiveLauncher re-resolves DSH exactly like the agent runtime does at
// start time (PATH first, then the per-user fallbacks) and fails when the
// freshly installed launcher is not the executable agents would actually use.
func (i Installer) verifyActiveLauncher(ctx context.Context, launcherPath, version string) error {
	provider := Provider{
		LookPath:    i.LookPath,
		Run:         i.Run,
		UserHomeDir: i.UserHomeDir,
		GOOS:        i.GOOS,
	}
	active, err := provider.Resolve(ctx)
	if err != nil {
		return fmt.Errorf("%w: resolve the DSH executable agents will start: %v", ErrVerificationFailed, err)
	}
	if !sameExecutablePath(active.Path, launcherPath, i.resolvedGOOS()) {
		return fmt.Errorf("%w: agents would start \"%s\" (%s) instead of the newly installed launcher \"%s\" (%s); remove the other DSH from PATH or put \"%s\" first in PATH",
			ErrPathConflict,
			filepath.Clean(active.Path),
			describeDSHVersion(active.Version),
			filepath.Clean(launcherPath),
			describeDSHVersion(version),
			filepath.Dir(filepath.Clean(launcherPath)),
		)
	}
	if strings.TrimSpace(active.Version) != strings.TrimSpace(version) {
		return fmt.Errorf("%w: %q reports %s but the launcher reports %s",
			ErrVerificationFailed,
			launcherPath,
			describeDSHVersion(active.Version),
			describeDSHVersion(version),
		)
	}
	if !IsSupported(version) {
		return fmt.Errorf("%w: DSH %s is older than the minimum supported version 0.1.5", ErrVerificationFailed, describeDSHVersion(version))
	}
	return nil
}

func sameExecutablePath(activePath, launcherPath, goos string) bool {
	if strings.TrimSpace(activePath) == "" {
		return false
	}
	if goos == "windows" {
		return strings.EqualFold(filepath.Clean(activePath), filepath.Clean(launcherPath))
	}
	return filepath.Clean(activePath) == filepath.Clean(launcherPath)
}

func describeDSHVersion(version string) string {
	if strings.TrimSpace(version) == "" {
		return "unknown version"
	}
	return version
}

func reportProgress(report ProgressReporter, stage string, activityCount int) {
	if report != nil {
		report(InstallProgress{Stage: stage, ActivityCount: activityCount})
	}
}

func persistLauncherPath(home, goos string) error {
	if goos == "windows" {
		// CSGClaw resolves the managed Windows launcher directly. Avoid invoking
		// setx here because it can truncate an existing user PATH.
		return nil
	}
	profileName := ".profile"
	switch filepath.Base(strings.TrimSpace(os.Getenv("SHELL"))) {
	case "zsh":
		profileName = ".zprofile"
	case "bash":
		profileName = ".bash_profile"
	}
	profilePath := filepath.Join(home, profileName)
	const pathLine = `export PATH="$HOME/.local/bin:$PATH"`
	contents, err := os.ReadFile(profilePath)
	if err == nil && strings.Contains(string(contents), pathLine) {
		return nil
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: read shell profile: %v", ErrInstallFailed, err)
	}
	prefix := ""
	if len(contents) > 0 && contents[len(contents)-1] != '\n' {
		prefix = "\n"
	}
	entry := prefix + "# Added by CSGClaw for DeepSeek Harness\n" + pathLine + "\n"
	file, err := os.OpenFile(profilePath, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return fmt.Errorf("%w: update shell profile: %v", ErrInstallFailed, err)
	}
	defer file.Close()
	if _, err := file.WriteString(entry); err != nil {
		return fmt.Errorf("%w: update shell profile: %v", ErrInstallFailed, err)
	}
	return nil
}

func (i Installer) run(ctx context.Context, path string, args ...string) ([]byte, error) {
	if i.Run != nil {
		return i.Run(ctx, path, args...)
	}
	return exec.CommandContext(ctx, path, args...).CombinedOutput()
}

func (i Installer) runNPM(
	ctx context.Context,
	path string,
	nodeBinDir string,
	report ProgressReporter,
	args ...string,
) ([]byte, error) {
	if i.Run != nil {
		return i.Run(ctx, path, args...)
	}
	collector := &installOutputCollector{report: report}
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Env = prependExecutablePath(os.Environ(), nodeBinDir, i.resolvedGOOS())
	cmd.Stdout = collector
	cmd.Stderr = collector
	err := cmd.Run()
	collector.flushProgress()
	return collector.outputBytes(), err
}

func prependExecutablePath(environment []string, directory, goos string) []string {
	directory = strings.TrimSpace(directory)
	out := append([]string(nil), environment...)
	if directory == "" {
		return out
	}
	separator := ":"
	if goos == "windows" {
		separator = ";"
	}
	for index, entry := range out {
		key, value, found := strings.Cut(entry, "=")
		if found && strings.EqualFold(strings.TrimSpace(key), "PATH") {
			out[index] = key + "=" + directory + separator + value
			return out
		}
	}
	return append(out, "PATH="+directory)
}

type installOutputCollector struct {
	mu            sync.Mutex
	output        []byte
	pending       string
	activityCount int
	reportedCount int
	report        ProgressReporter
}

func (w *installOutputCollector) Write(data []byte) (int, error) {
	w.mu.Lock()
	w.output = append(w.output, data...)
	const outputLimit = 64 * 1024
	if len(w.output) > outputLimit {
		w.output = append([]byte(nil), w.output[len(w.output)-outputLimit:]...)
	}
	lines := strings.Split(w.pending+string(data), "\n")
	w.pending = lines[len(lines)-1]
	for _, line := range lines[:len(lines)-1] {
		if strings.Contains(line, "http fetch GET") {
			w.activityCount++
		}
	}
	activityCount := w.activityCount
	shouldReport := activityCount > 0 && (w.reportedCount == 0 || activityCount-w.reportedCount >= 10)
	if shouldReport {
		w.reportedCount = activityCount
	}
	w.mu.Unlock()
	if shouldReport {
		reportProgress(w.report, InstallStageInstalling, activityCount)
	}
	return len(data), nil
}

func (w *installOutputCollector) flushProgress() {
	w.mu.Lock()
	activityCount := w.activityCount
	shouldReport := activityCount > w.reportedCount
	w.reportedCount = activityCount
	w.mu.Unlock()
	if shouldReport {
		reportProgress(w.report, InstallStageInstalling, activityCount)
	}
}

func (w *installOutputCollector) outputBytes() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]byte(nil), w.output...)
}

const managedLauncherMarker = "Managed by CSGClaw for DeepSeek Harness"

func createLauncher(actualPath, launcherPath, nodeBinDir, goos string) error {
	if err := os.MkdirAll(filepath.Dir(launcherPath), 0o755); err != nil {
		return fmt.Errorf("%w: prepare launcher directory: %v", ErrInstallFailed, err)
	}
	contents := managedLauncherContents(actualPath, nodeBinDir, goos)
	if info, err := os.Lstat(launcherPath); err == nil {
		if info.Mode()&os.ModeSymlink != 0 {
			target, readErr := os.Readlink(launcherPath)
			if readErr == nil && filepath.Clean(target) == filepath.Clean(actualPath) && len(contents) == 0 {
				return nil
			}
			if removeErr := os.Remove(launcherPath); removeErr != nil {
				return fmt.Errorf("%w: replace launcher: %v", ErrInstallFailed, removeErr)
			}
		} else if existing, readErr := os.ReadFile(launcherPath); readErr == nil && strings.Contains(string(existing), managedLauncherMarker) {
			if len(contents) == 0 {
				if removeErr := os.Remove(launcherPath); removeErr != nil {
					return fmt.Errorf("%w: replace managed launcher: %v", ErrInstallFailed, removeErr)
				}
			} else {
				if string(existing) == string(contents) {
					return nil
				}
				if writeErr := os.WriteFile(launcherPath, contents, 0o755); writeErr != nil {
					return fmt.Errorf("%w: update managed launcher: %v", ErrInstallFailed, writeErr)
				}
				return nil
			}
		} else {
			if readErr != nil {
				return fmt.Errorf("%w: inspect launcher: %v", ErrInstallFailed, readErr)
			}
			// A hand-written or npm-generated shim may be present. Keep one
			// backup for the user, then replace it instead of failing the
			// install forever.
			backupPath := launcherPath + ".csgclaw-backup"
			if _, statErr := os.Lstat(backupPath); errors.Is(statErr, os.ErrNotExist) {
				_ = os.WriteFile(backupPath, existing, info.Mode().Perm())
			}
			if len(contents) > 0 {
				if writeErr := os.WriteFile(launcherPath, contents, 0o755); writeErr != nil {
					return fmt.Errorf("%w: replace launcher: %v", ErrInstallFailed, writeErr)
				}
				return nil
			}
			if removeErr := os.Remove(launcherPath); removeErr != nil {
				return fmt.Errorf("%w: replace launcher: %v", ErrInstallFailed, removeErr)
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%w: inspect launcher: %v", ErrInstallFailed, err)
	}

	if len(contents) > 0 {
		if err := os.WriteFile(launcherPath, contents, 0o755); err != nil {
			return fmt.Errorf("%w: create launcher: %v", ErrInstallFailed, err)
		}
		return nil
	}
	if goos == "windows" {
		contents := []byte("@echo off\r\n\"" + actualPath + "\" %*\r\n")
		if err := os.WriteFile(launcherPath, contents, 0o755); err != nil {
			return fmt.Errorf("%w: create launcher: %v", ErrInstallFailed, err)
		}
		return nil
	}
	if err := os.Symlink(actualPath, launcherPath); err != nil {
		return fmt.Errorf("%w: create launcher: %v", ErrInstallFailed, err)
	}
	return nil
}

func managedLauncherContents(actualPath, nodeBinDir, goos string) []byte {
	nodeBinDir = strings.TrimSpace(nodeBinDir)
	if nodeBinDir == "" {
		return nil
	}
	if goos == "windows" {
		return []byte("@echo off\r\nrem " + managedLauncherMarker + "\r\nset \"PATH=" + nodeBinDir + ";%PATH%\"\r\ncall \"" + actualPath + "\" %*\r\n")
	}
	return []byte("#!/bin/sh\n# " + managedLauncherMarker + "\nPATH=" + shellQuote(nodeBinDir) + ":$PATH\nexport PATH\nexec " + shellQuote(actualPath) + " \"$@\"\n")
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", `'"'"'`) + "'"
}

func commandOutputSuffix(output []byte) string {
	value := strings.TrimSpace(string(output))
	if value == "" {
		return ""
	}
	const limit = 4096
	if len(value) > limit {
		value = value[len(value)-limit:]
	}
	return ": " + value
}
