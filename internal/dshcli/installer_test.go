package dshcli

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
)

func TestInstallerUsesUserPrefixDomesticRegistryAndVerifies(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink launchers are unavailable without Windows developer mode; the .cmd launcher path is covered by TestInstallerSucceedsWhenLauncherIsResolvedFromPath")
	}
	if DefaultPackage != "@deepseek-ai/dsh@"+DefaultVersion {
		t.Fatalf("DefaultPackage = %q, want pinned DSH release candidate", DefaultPackage)
	}
	home := t.TempDir()
	installRoot := filepath.Join(home, ".local", "share", "deepseek-harness")
	launcher := filepath.Join(home, ".local", "bin", "dsh")
	t.Setenv(InstallRootEnv, installRoot)
	t.Setenv(InstallPackageEnv, "")
	t.Setenv("NPM_CONFIG_REGISTRY", "")
	t.Setenv("SHELL", "/bin/zsh")
	var npmArgs []string
	var stages []string

	info, err := (Installer{
		LookPath: func(name string) (string, error) {
			if name == "dsh" {
				return launcher, nil
			}
			return "/test/bin/" + name, nil
		},
		UserHomeDir: func() (string, error) { return home, nil },
		GOOS:        "linux",
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			if path == "/test/bin/node" {
				return []byte("v24.21.0"), nil
			}
			if path == "/test/bin/npm" {
				if len(args) > 0 && args[0] == "view" {
					return []byte(`{"node":">=24.9.0"}`), nil
				}
				npmArgs = append([]string(nil), args...)
				actual := filepath.Join(installRoot, "bin", "dsh")
				if err := os.MkdirAll(filepath.Dir(actual), 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
					return nil, err
				}
				return []byte("installed"), nil
			}
			return []byte("dsh " + DefaultVersion), nil
		},
	}).InstallWithProgress(context.Background(), func(progress InstallProgress) {
		stages = append(stages, progress.Stage)
	})
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	wantArgs := []string{
		"install",
		"-g",
		"--prefix=" + installRoot,
		"--registry=" + DefaultRegistry,
		"--loglevel=http",
		"--no-progress",
		"--no-audit",
		"--no-fund",
		"--prefer-offline=false",
		"--prefer-online",
		DefaultPackage,
	}
	if !slices.Equal(npmArgs, wantArgs) {
		t.Fatalf("npm args = %q, want %q", npmArgs, wantArgs)
	}
	if info.Path != launcher || info.Version != DefaultVersion {
		t.Fatalf("Install() info = %+v", info)
	}
	launcherTarget, err := os.Readlink(launcher)
	if err != nil || launcherTarget != filepath.Join(installRoot, "bin", "dsh") {
		t.Fatalf("launcher target = %q, error = %v", launcherTarget, err)
	}
	profile, err := os.ReadFile(filepath.Join(home, ".zprofile"))
	if err != nil || !strings.Contains(string(profile), `export PATH="$HOME/.local/bin:$PATH"`) {
		t.Fatalf("zprofile = %q, error = %v", profile, err)
	}
	wantStages := []string{
		InstallStageChecking,
		InstallStageInstalling,
		InstallStageLinking,
		InstallStageVerifying,
		InstallStageConfiguring,
		InstallStageCompleted,
	}
	if !slices.Equal(stages, wantStages) {
		t.Fatalf("progress stages = %q, want %q", stages, wantStages)
	}
}

func TestInstallOutputCollectorReportsRealNPMActivity(t *testing.T) {
	var reports []InstallProgress
	collector := &installOutputCollector{report: func(progress InstallProgress) {
		reports = append(reports, progress)
	}}
	for index := 0; index < 12; index++ {
		if _, err := collector.Write([]byte("npm http fetch GET 200 package\n")); err != nil {
			t.Fatal(err)
		}
	}
	collector.flushProgress()
	if len(reports) != 3 {
		t.Fatalf("progress reports = %+v, want counts 1, 11, and 12", reports)
	}
	if reports[0].ActivityCount != 1 || reports[1].ActivityCount != 11 || reports[2].ActivityCount != 12 {
		t.Fatalf("progress reports = %+v, want counts 1, 11, and 12", reports)
	}
}

func TestInstallerFallsBackToManagedNode(t *testing.T) {
	for _, test := range []struct {
		name     string
		lookPath func(string) (string, error)
		nodeOut  string
	}{
		{
			name:     "Node missing",
			lookPath: func(string) (string, error) { return "", os.ErrNotExist },
		},
		{
			name: "npm missing",
			lookPath: func(name string) (string, error) {
				if name == "node" {
					return "/system/node", nil
				}
				return "", os.ErrNotExist
			},
			nodeOut: "v24.21.0",
		},
		{
			name: "Node incompatible",
			lookPath: func(name string) (string, error) {
				if name == "dsh" {
					return "", os.ErrNotExist
				}
				return "/system/" + name, nil
			},
			nodeOut: "v22.18.0",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			home := t.TempDir()
			installRoot := filepath.Join(home, "dsh")
			t.Setenv(InstallRootEnv, installRoot)
			nodeRoot := filepath.Join(installRoot, "node-v24.21.0-linux-amd64")
			nodePath := filepath.Join(nodeRoot, "bin", "node")
			npmCLI := filepath.Join(nodeRoot, "lib", "node_modules", "npm", "bin", "npm-cli.js")
			managedCalls := 0
			var npmInvocation []string
			var stages []string
			info, err := (Installer{
				LookPath:    test.lookPath,
				UserHomeDir: func() (string, error) { return home, nil },
				GOOS:        "linux",
				GOARCH:      "amd64",
				InstallManagedNode: func(context.Context, string, ProgressReporter) (nodeRuntime, error) {
					managedCalls++
					for _, path := range []string{nodePath, npmCLI} {
						if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
							return nodeRuntime{}, err
						}
						if err := os.WriteFile(path, []byte("test"), 0o755); err != nil {
							return nodeRuntime{}, err
						}
					}
					return managedNodeRuntimeAt(nodeRoot, "linux"), nil
				},
				Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
					if path == "/system/node" {
						return []byte(test.nodeOut), nil
					}
					if path == "/system/npm" && len(args) > 0 && args[0] == "view" {
						return []byte(`{"node":">=24.9.0"}`), nil
					}
					if path == nodePath && len(args) == 1 && args[0] == "--version" {
						return []byte("v24.21.0"), nil
					}
					if path == nodePath && len(args) > 1 && args[0] == npmCLI {
						npmInvocation = append([]string(nil), args...)
						actual := filepath.Join(installRoot, "bin", "dsh")
						if err := os.MkdirAll(filepath.Dir(actual), 0o755); err != nil {
							return nil, err
						}
						if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
							return nil, err
						}
						return []byte("installed"), nil
					}
					return []byte("dsh " + DefaultVersion), nil
				},
			}).InstallWithProgress(context.Background(), func(progress InstallProgress) {
				stages = append(stages, progress.Stage)
			})
			if err != nil {
				t.Fatalf("Install() error = %v", err)
			}
			if managedCalls != 1 || info.Version != DefaultVersion {
				t.Fatalf("managed calls = %d, info = %+v", managedCalls, info)
			}
			if len(npmInvocation) == 0 || npmInvocation[0] != npmCLI {
				t.Fatalf("npm invocation = %q, want managed npm CLI prefix", npmInvocation)
			}
			if !slices.Contains(stages, InstallStageNode) {
				t.Fatalf("stages = %q, want %q", stages, InstallStageNode)
			}
			launcher, readErr := os.ReadFile(filepath.Join(home, ".local", "bin", "dsh"))
			if readErr != nil || !strings.Contains(string(launcher), nodeRoot) || !strings.Contains(string(launcher), managedLauncherMarker) {
				t.Fatalf("launcher = %q, error = %v", launcher, readErr)
			}
		})
	}
}

func TestManagedNodeIsAvailableToNPMInstallScripts(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixture is Unix-only")
	}
	home := t.TempDir()
	installRoot := filepath.Join(home, "dsh")
	nodeRoot := filepath.Join(installRoot, "node-v24.21.0-linux-amd64")
	nodePath := filepath.Join(nodeRoot, "bin", "node")
	npmCLI := filepath.Join(nodeRoot, "lib", "node_modules", "npm", "bin", "npm-cli.js")
	actualDSH := filepath.Join(installRoot, "bin", "dsh")
	for _, path := range []string{nodePath, npmCLI} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	nodeScript := "#!/bin/sh\nif [ \"$1\" = \"--version\" ]; then echo v24.21.0; exit 0; fi\nexec /bin/sh \"$@\"\n"
	if err := os.WriteFile(nodePath, []byte(nodeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	npmScript := "#!/bin/sh\n[ \"$(command -v node)\" = " + shellQuote(nodePath) + " ] || exit 42\nmkdir -p " + shellQuote(filepath.Dir(actualDSH)) + "\nprintf '#!/bin/sh\\necho dsh " + DefaultVersion + "\\n' > " + shellQuote(actualDSH) + "\nchmod +x " + shellQuote(actualDSH) + "\n"
	if err := os.WriteFile(npmCLI, []byte(npmScript), 0o755); err != nil {
		t.Fatal(err)
	}

	t.Setenv(InstallRootEnv, installRoot)
	info, err := (Installer{
		LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
		UserHomeDir: func() (string, error) { return home, nil },
		GOOS:        "linux",
		GOARCH:      "amd64",
		InstallManagedNode: func(context.Context, string, ProgressReporter) (nodeRuntime, error) {
			return managedNodeRuntimeAt(nodeRoot, "linux"), nil
		},
	}).Install(context.Background())
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if info.Version != DefaultVersion {
		t.Fatalf("Install() version = %q, want %q", info.Version, DefaultVersion)
	}
}

func TestInstallerReportsManagedNodeFailure(t *testing.T) {
	home := t.TempDir()
	_, err := (Installer{
		LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
		UserHomeDir: func() (string, error) { return home, nil },
		InstallManagedNode: func(context.Context, string, ProgressReporter) (nodeRuntime, error) {
			return nodeRuntime{}, errors.New("download failed")
		},
	}).Install(context.Background())
	if err == nil || !errors.Is(err, ErrNodeInstallFailed) {
		t.Fatalf("Install() error = %v, want ErrNodeInstallFailed", err)
	}
}

func TestDefaultNodeEnginesRangeMatchesDSHRequirement(t *testing.T) {
	requirement, err := parseNodeRange(DefaultNodeEnginesRange)
	if err != nil {
		t.Fatalf("parseNodeRange(%q) error = %v", DefaultNodeEnginesRange, err)
	}
	for _, test := range []struct {
		version string
		want    bool
	}{
		{version: "v22.19.0", want: false},
		{version: "v24.0.0", want: false},
		{version: "v24.8.9", want: false},
		{version: "v24.9.0", want: true},
		{version: "v24.9.1", want: true},
		{version: "v24.10.0", want: true},
		{version: "v24.16.0", want: true},
		{version: "v25.1.0", want: true},
		{version: "unknown", want: false},
	} {
		if got := requirement.allowsVersion(test.version); got != test.want {
			t.Fatalf("%q allows %q = %v, want %v", DefaultNodeEnginesRange, test.version, got, test.want)
		}
	}
}

func TestNodeRangeSyntax(t *testing.T) {
	for _, test := range []struct {
		spec    string
		version string
		want    bool
	}{
		{spec: "^24.9.0", version: "24.9.0", want: true},
		{spec: "^24.9.0", version: "24.99.0", want: true},
		{spec: "^24.9.0", version: "25.0.0", want: false},
		{spec: "~24.9.0", version: "24.9.5", want: true},
		{spec: "~24.9.0", version: "24.10.0", want: false},
		{spec: "24.x", version: "24.0.1", want: true},
		{spec: "24.x", version: "25.0.0", want: false},
		{spec: ">=24.9.0 <25.0.0", version: "24.12.0", want: true},
		{spec: ">=24.9.0 <25.0.0", version: "25.0.0", want: false},
		{spec: "18.x || >=22.19.0", version: "20.0.0", want: false},
		{spec: "18.x || >=22.19.0", version: "22.19.0", want: true},
		{spec: ">= 24.9.0", version: "24.9.0", want: true},
		{spec: "=24.9.0", version: "24.9.1", want: false},
		{spec: "^0.2.3", version: "0.2.9", want: true},
		{spec: "^0.2.3", version: "0.3.0", want: false},
		{spec: "24.9.0", version: "24.9.0", want: true},
		{spec: "24.9.0", version: "24.9.1", want: false},
	} {
		requirement, err := parseNodeRange(test.spec)
		if err != nil {
			t.Fatalf("parseNodeRange(%q) error = %v", test.spec, err)
		}
		if got := requirement.allowsVersion(test.version); got != test.want {
			t.Fatalf("%q allows %q = %v, want %v", test.spec, test.version, got, test.want)
		}
	}
	for _, spec := range []string{"", "latest", ">=24.9.0 <", "foo || bar"} {
		if _, err := parseNodeRange(spec); err == nil {
			t.Fatalf("parseNodeRange(%q) error = nil, want parse failure", spec)
		}
	}
}

func TestInstallerReadsNodeEnginesFromRegistry(t *testing.T) {
	var viewArgs []string
	installer := Installer{
		LookPath: func(name string) (string, error) { return "/test/bin/" + name, nil },
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			viewArgs = append([]string(nil), args...)
			return []byte(`{"node":">=24.9.0"}`), nil
		},
	}
	requirement, err := installer.resolveNodeEnginesRange(context.Background(), "pkg@1.2.3", "https://registry.example")
	if err != nil {
		t.Fatalf("resolveNodeEnginesRange() error = %v", err)
	}
	if requirement.String() != ">=24.9.0" || !requirement.allowsVersion("v24.9.0") || requirement.allowsVersion("v24.8.0") {
		t.Fatalf("requirement = %+v, want the registry engines range", requirement)
	}
	wantArgs := []string{"view", "pkg@1.2.3", "engines", "--json", "--registry=https://registry.example"}
	if !slices.Equal(viewArgs, wantArgs) {
		t.Fatalf("npm view args = %q, want %q", viewArgs, wantArgs)
	}
}

func TestInstallerReportsPathConflictWhenOlderDSHShadowsLauncher(t *testing.T) {
	home := t.TempDir()
	installRoot := filepath.Join(home, "share")
	t.Setenv(InstallRootEnv, installRoot)
	launcher := filepath.Join(home, ".local", "bin", "dsh.cmd")
	older := filepath.Join(home, "npm-global", "dsh.cmd")
	info, err := (Installer{
		LookPath: func(name string) (string, error) {
			if name == "dsh" {
				return older, nil
			}
			return "/test/bin/" + name, nil
		},
		UserHomeDir: func() (string, error) { return home, nil },
		GOOS:        "windows",
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			switch {
			case path == "/test/bin/node":
				return []byte("v24.21.0"), nil
			case path == "/test/bin/npm" && len(args) > 0 && args[0] == "view":
				return []byte("{\"node\":\">=24.9.0\"}"), nil
			case path == "/test/bin/npm":
				actual := filepath.Join(installRoot, "dsh.cmd")
				if err := os.MkdirAll(installRoot, 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
					return nil, err
				}
				return []byte("installed"), nil
			case path == launcher:
				return []byte("dsh " + DefaultVersion), nil
			case path == older:
				return []byte("dsh 0.1.4"), nil
			default:
				return nil, fmt.Errorf("unexpected command %q", path)
			}
		},
	}).Install(context.Background())
	if !errors.Is(err, ErrPathConflict) {
		t.Fatalf("Install() error = %v, want ErrPathConflict", err)
	}
	if info.Path != "" || info.Version != "" {
		t.Fatalf("Install() info = %+v, want no installed info on conflict", info)
	}
	for _, want := range []string{older, "0.1.4", DefaultVersion, launcher} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("conflict error %q does not mention %q", err.Error(), want)
		}
	}
	// The UI adds its own localized "installation did not take effect" prefix;
	// the backend message must carry the reason only so the two do not repeat.
	if strings.Contains(err.Error(), "did not take effect") {
		t.Fatalf("conflict error %q repeats the UI prefix", err.Error())
	}
}

func TestInstallerSucceedsWhenLauncherIsResolvedFromPath(t *testing.T) {
	home := t.TempDir()
	installRoot := filepath.Join(home, "share")
	t.Setenv(InstallRootEnv, installRoot)
	launcher := filepath.Join(home, ".local", "bin", "dsh.cmd")
	info, err := (Installer{
		LookPath: func(name string) (string, error) {
			if name == "dsh" {
				return launcher, nil
			}
			return "/test/bin/" + name, nil
		},
		UserHomeDir: func() (string, error) { return home, nil },
		GOOS:        "windows",
		Run: func(_ context.Context, path string, args ...string) ([]byte, error) {
			if path == "/test/bin/node" {
				return []byte("v24.21.0"), nil
			}
			if path == "/test/bin/npm" {
				if len(args) > 0 && args[0] == "view" {
					return []byte("{\"node\":\">=24.9.0\"}"), nil
				}
				actual := filepath.Join(installRoot, "dsh.cmd")
				if err := os.MkdirAll(installRoot, 0o755); err != nil {
					return nil, err
				}
				if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
					return nil, err
				}
				return []byte("installed"), nil
			}
			return []byte("dsh " + DefaultVersion), nil
		},
	}).Install(context.Background())
	if err != nil {
		t.Fatalf("Install() error = %v", err)
	}
	if info.Path != launcher || info.Version != DefaultVersion {
		t.Fatalf("Install() info = %+v", info)
	}
	launcherBody, readErr := os.ReadFile(launcher)
	if readErr != nil || !strings.Contains(string(launcherBody), filepath.Join(installRoot, "dsh.cmd")) {
		t.Fatalf("launcher = %q, error = %v; want wrapper for the installed CLI", launcherBody, readErr)
	}
}

func TestCreateLauncherOverwritesNonManagedLauncherWithBackup(t *testing.T) {
	root := t.TempDir()
	actual := filepath.Join(root, "share", "dsh.cmd")
	launcher := filepath.Join(root, "bin", "dsh.cmd")
	for _, path := range []string{actual, launcher} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, []byte("custom launcher"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createLauncher(actual, launcher, "", "windows"); err != nil {
		t.Fatalf("createLauncher() error = %v", err)
	}
	replaced, err := os.ReadFile(launcher)
	if err != nil || !strings.Contains(string(replaced), actual) {
		t.Fatalf("launcher = %q, error = %v; want managed launcher for %s", replaced, err, actual)
	}
	backup, err := os.ReadFile(launcher + ".csgclaw-backup")
	if err != nil || string(backup) != "custom launcher" {
		t.Fatalf("backup = %q, error = %v; want original launcher preserved", backup, err)
	}
}

func TestCreateLauncherCanReturnFromManagedNodeToSystemNode(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink launchers are unavailable without Windows developer mode")
	}
	root := t.TempDir()
	actual := filepath.Join(root, "share", "dsh")
	launcher := filepath.Join(root, "bin", "dsh")
	if err := os.MkdirAll(filepath.Dir(actual), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actual, []byte("test"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(launcher), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(launcher, managedLauncherContents(actual, filepath.Join(root, "node", "bin"), "linux"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := createLauncher(actual, launcher, "", "linux"); err != nil {
		t.Fatalf("createLauncher() error = %v", err)
	}
	target, err := os.Readlink(launcher)
	if err != nil || target != actual {
		t.Fatalf("launcher target = %q, error = %v", target, err)
	}
}
