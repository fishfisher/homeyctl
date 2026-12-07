package update

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise the installer without network access, including refusing to replace
// an existing installation when the downloaded Linux binary fails verification.
func TestInstallScriptPlatforms(t *testing.T) {
	script, err := filepath.Abs("../../install.sh")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		os, arch, asset string
		corrupt         bool
	}{
		{"Linux", "x86_64", "homeyctl-linux-amd64", false},
		{"Linux", "aarch64", "homeyctl-linux-arm64", false},
		{"Darwin", "arm64", "homeyctl-darwin-arm64", false},
		{"Darwin", "x86_64", "homeyctl-darwin-amd64", false},
		{"Linux", "aarch64", "homeyctl-linux-arm64", true},
	} {
		name := tc.asset
		if tc.corrupt {
			name += "-corrupt"
		}
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			mockBin := filepath.Join(dir, "mock-bin")
			installDir := filepath.Join(dir, "installed")
			for _, path := range []string{mockBin, installDir} {
				if err := os.Mkdir(path, 0o700); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, content string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(content), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			binary := "#!/bin/sh\necho fixture-version\n"
			expected := sha([]byte(binary))
			if tc.corrupt {
				expected = strings.Repeat("0", 64)
			}
			write(filepath.Join(dir, "binary"), binary)
			write(filepath.Join(dir, "checksums.txt"), expected+"  "+tc.asset+"\n")
			target := filepath.Join(installDir, "homeyctl")
			write(target, "old-installation")
			write(filepath.Join(mockBin, "uname"), `#!/bin/sh
case "$1" in
  -s) echo "$TEST_OS" ;;
  -m) echo "$TEST_ARCH" ;;
  *) exit 1 ;;
esac
`)
			write(filepath.Join(mockBin, "curl"), `#!/bin/sh
set -eu
while [ "$#" -gt 0 ]; do
  case "$1" in
    -o) output=$2; shift 2 ;;
    https://*) url=$1; shift ;;
    *) shift ;;
  esac
done
case "${url##*/}" in
  checksums.txt) cp "$TEST_FIXTURE/checksums.txt" "$output" ;;
  "$TEST_ASSET") cp "$TEST_FIXTURE/binary" "$output" ;;
  *) exit 1 ;;
esac
`)
			cmd := exec.Command("sh", script)
			cmd.Env = append(os.Environ(),
				"PATH="+mockBin+string(os.PathListSeparator)+os.Getenv("PATH"),
				"TEST_OS="+tc.os, "TEST_ARCH="+tc.arch,
				"TEST_ASSET="+tc.asset, "TEST_FIXTURE="+dir,
				"HOMEYCTL_BIN_DIR="+installDir, "HOMEYCTL_VERSION=v0.0.0",
				"HOMEYCTL_SKIP_CHECKSUM=0")
			out, err := cmd.CombinedOutput()
			installed, readErr := os.ReadFile(target)
			if readErr != nil {
				t.Fatal(readErr)
			}
			if tc.corrupt {
				if err == nil || !strings.Contains(string(out), "checksum mismatch") || string(installed) != "old-installation" {
					t.Fatalf("corrupt download changed installation or was not rejected: %v\n%s", err, out)
				}
			} else if err != nil || string(installed) != binary {
				t.Fatalf("install failed: %v\n%s", err, out)
			}
		})
	}
}
