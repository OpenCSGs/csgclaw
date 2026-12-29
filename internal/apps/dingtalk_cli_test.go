package apps

import "testing"

func TestDingtalkReleasesUseOfficialGiteeMirrorWithGitHubFallback(t *testing.T) {
	packages, err := loadPackages()
	if err != nil {
		t.Fatal(err)
	}
	spec := packages["dingtalk"].CLI.Install
	if err := spec.Validate(); err != nil {
		t.Fatalf("DingTalk CLI spec: %v", err)
	}
	assets := map[string]string{
		"linux-amd64":   "dws-linux-amd64.tar.gz",
		"linux-arm64":   "dws-linux-arm64.tar.gz",
		"windows-amd64": "dws-windows-amd64.zip",
		"windows-arm64": "dws-windows-arm64.zip",
		"darwin-amd64":  "dws-darwin-amd64.tar.gz",
		"darwin-arm64":  "dws-darwin-arm64.tar.gz",
	}
	if len(spec.Releases) != len(assets) {
		t.Fatalf("DingTalk releases = %d, want %d", len(spec.Releases), len(assets))
	}
	version := "v" + spec.Version
	for platform, asset := range assets {
		archive, ok := spec.Releases[platform]
		if !ok {
			t.Fatalf("missing platform %s", platform)
		}
		wantURL := "https://gitee.com/dingtalk-real-ai/dingtalk-workspace-cli/releases/download/" + version + "/" + asset
		wantFallback := "https://github.com/DingTalk-Real-AI/dingtalk-workspace-cli/releases/download/" + version + "/" + asset
		if archive.URL != wantURL || len(archive.FallbackURLs) != 1 || archive.FallbackURLs[0] != wantFallback {
			t.Fatalf("%s archive = %+v", platform, archive)
		}
		if len(archive.SHA256) != 64 {
			t.Fatalf("%s checksum = %q", platform, archive.SHA256)
		}
	}
}
