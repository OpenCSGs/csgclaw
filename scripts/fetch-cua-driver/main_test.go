package main

import (
	"encoding/hex"
	"strings"
	"testing"
)

func TestTargets(t *testing.T) {
	for _, test := range []struct{ platform, arch, suffix string }{
		{"darwin", "amd64", "darwin-universal-binary.tar.gz"},
		{"darwin", "arm64", "darwin-universal-binary.tar.gz"},
		{"linux", "amd64", "linux-x86_64-binary.tar.gz"},
		{"linux", "arm64", "linux-arm64-binary.tar.gz"},
		{"windows", "amd64", "windows-x86_64-binary.zip"},
		{"windows", "arm64", "windows-arm64-binary.zip"},
	} {
		name, digest, err := target(test.platform, test.arch)
		sum, decodeErr := hex.DecodeString(digest)
		if err != nil || !strings.HasSuffix(name, "-"+test.suffix) || decodeErr != nil || len(sum) != 32 {
			t.Errorf("%s/%s: %q, %q, %v", test.platform, test.arch, name, digest, err)
		}
	}
	for _, pair := range [][2]string{{"darwin", "386"}, {"freebsd", "amd64"}} {
		if _, _, err := target(pair[0], pair[1]); err == nil {
			t.Errorf("unexpected support for %v", pair)
		}
	}
}
