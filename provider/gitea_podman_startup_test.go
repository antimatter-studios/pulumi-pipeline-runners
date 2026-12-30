package pipelinerunners

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// Use a stand-in CLI to recreate an interrupted engine's persistent state without
// a daemon, container privileges or access to a registry.
func TestGiteaPodmanStartupRestoresVolumesAndRunsOneContainer(t *testing.T) {
	for _, test := range []struct {
		name, fail, wantError string
	}{
		{name: "recovery"},
		{name: "volume path outside the store", fail: "path", wantError: "Unexpected mountpoint"},
		{name: "volume symlink", fail: "symlink", wantError: "Expected a directory"},
		{name: "store unreadable", fail: "volume"},
		{name: "stale container stuck", fail: "rm"},
		{name: "OCI runtime broken", fail: "run"},
	} {
		t.Run(test.name, func(t *testing.T) {
			if _, err := exec.LookPath("python3"); err != nil {
				t.Skip("python3 is not installed")
			}
			dir := t.TempDir()
			root := filepath.Join(dir, "volumes")
			cache := filepath.Join(root, "act-toolcache")
			intact := filepath.Join(root, "intact", "_data")
			outside := filepath.Join(dir, "external", "_data")
			writeStartupFixture(t, filepath.Join(intact, "preserved"), "cached bytes", 0o600)
			if err := os.Mkdir(cache, 0o700); err != nil {
				t.Fatal(err)
			}
			if test.fail == "symlink" {
				if err := os.Symlink(filepath.Dir(outside), filepath.Join(cache, "_data")); err != nil {
					t.Fatal(err)
				}
			}
			cacheMount := filepath.Join(cache, "_data")
			if test.fail == "path" {
				cacheMount = outside
			}
			volume := func(name, driver, mount string) map[string]any {
				return map[string]any{"Name": name, "Driver": driver, "Mountpoint": mount, "UID": os.Getuid(), "GID": os.Getgid()}
			}
			missing := filepath.Join(root, "another", "_data")
			volumes, err := json.Marshal([]any{
				volume("act-toolcache", "local", cacheMount),
				volume("another", "local", missing),
				volume("intact", "local", intact),
				volume("external", "plugin", outside),
			})
			if err != nil {
				t.Fatal(err)
			}
			writeStartupFixture(t, filepath.Join(dir, "volumes.json"), string(volumes), 0o600)
			catatonit := filepath.Join(dir, "catatonit")
			writeStartupFixture(t, catatonit, "", 0o755)
			writeStartupFixture(t, filepath.Join(dir, "podman"), fakeStartupPodman, 0o755)
			startup := filepath.Join(dir, giteaPodmanStartupFile)
			script := strings.Replace(giteaPodmanStartup, `"/usr/libexec/podman/catatonit"`, strconv.Quote(catatonit), 1)
			writeStartupFixture(t, startup, script, 0o755)
			cmd := exec.Command(startup)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STARTUP_TEST="+dir, "STARTUP_FAIL="+test.fail)
			out, err := cmd.CombinedOutput()
			if (err != nil) != (test.fail != "") || !strings.Contains(string(out), test.wantError) {
				t.Fatalf("startup result: %v\n%s", err, out)
			}
			calls, err := os.ReadFile(filepath.Join(dir, "calls"))
			if err != nil {
				t.Fatal(err)
			}
			got := strings.Split(strings.TrimSpace(string(calls)), "\n")
			want := []string{"volume ls --filter driver=local --filter driver=image --format json"}
			if test.fail != "volume" {
				want = append(want, "info --format {{.Store.VolumePath}}")
			}
			if test.fail == "" || test.fail == "rm" || test.fail == "run" {
				want = append(want, "ps -aq --filter name=^GITEA-ACTIONS-TASK-[0-9]+-",
					"ps -aq --filter label=io.pulumi-pipeline-runners.gitea-startup=true",
					"rm --force --ignore dead-job dead-service dead-probe")
			}
			if test.fail == "" || test.fail == "run" {
				want = append(want, "run")
			}
			if !slices.Equal(got, want) {
				t.Fatalf("Podman commands %q, want %q", got, want)
			}
			if strings.Contains(string(out), "Podman startup container completed") != (test.fail == "") {
				t.Fatalf("unexpected startup success message: %s", out)
			}
			if test.fail == "" {
				for _, path := range []string{cacheMount, missing} {
					st, err := os.Stat(path)
					if err != nil || !st.IsDir() || st.Mode().Perm() != 0o755 {
						t.Fatalf("expected a repaired data directory at %s: %v %v", path, st, err)
					}
				}
			}
			if data, err := os.ReadFile(filepath.Join(intact, "preserved")); err != nil || string(data) != "cached bytes" {
				t.Fatalf("existing volume data changed: %q, %v", data, err)
			}
			if _, err := os.Stat(outside); !os.IsNotExist(err) {
				t.Fatalf("unexpected change outside the volume store: %v", err)
			}
		})
	}
}

func writeStartupFixture(t *testing.T, path, body string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
}

const fakeStartupPodman = `#!/bin/sh
set -eu
case "$1" in
run) echo "$1" ;;
*) echo "$*" ;;
esac >> "$STARTUP_TEST/calls"
[ "$1" != "$STARTUP_FAIL" ] || exit 13
case "$*" in
"volume ls --filter driver=local --filter driver=image --format json") cat "$STARTUP_TEST/volumes.json" ;;
"info --format {{.Store.VolumePath}}") echo "$STARTUP_TEST/volumes" ;;
"ps -aq --filter name=^GITEA-ACTIONS-TASK-[0-9]+-") printf 'dead-job\ndead-service\n' ;;
"ps -aq --filter label=io.pulumi-pipeline-runners.gitea-startup=true") echo dead-probe ;;
"rm --force --ignore dead-job dead-service dead-probe")
    [ -d "$STARTUP_TEST/volumes/act-toolcache/_data" ]
    [ -d "$STARTUP_TEST/volumes/another/_data" ]
    ;;
run\ --rm\ --network=none\ --volume\ /probe-volume\ --label\ io.pulumi-pipeline-runners.gitea-startup=true\ --rootfs\ *)
    [ -x "$9/check" ]
    [ "${10}" = /check ]
    [ "${11}" = --version ]
    ;;
*) exit 12 ;;
esac
`
