package pipelinerunners

const (
	giteaPodmanStartupFile = "gitea-startup"
	// Gitea runner's internal/app/run/runner.go builds this prefix from the numeric task ID.
	// act/runner/run_context.go uses it for the job, its services and its workspace volumes.
	giteaTaskNameFilter = "^GITEA-ACTIONS-TASK-[0-9]+-"
)

const giteaPodmanStartup = `#!/usr/bin/env python3
import json
import os
from pathlib import Path
import re
import shutil
import stat
import subprocess
import tempfile

CATATONIT = "/usr/libexec/podman/catatonit"
PROBE_LABEL = "io.pulumi-pipeline-runners.gitea-startup=true"


def podman_output(*args):
    return subprocess.check_output(["podman", *args], text=True)


def podman_run(*args):
    subprocess.run(["podman", *args], check=True, stdout=subprocess.DEVNULL)


def ensure_directory(path, mode, owner):
    try:
        path.mkdir(mode=mode)
    except FileExistsError:
        if not stat.S_ISDIR(path.lstat().st_mode):
            raise ValueError(f"Expected a directory at {path}")
        return False
    try:
        os.chown(path, *owner, follow_symlinks=False)
    except OSError:
        path.rmdir()
        raise
    return True


def repair_volumes():
    # Libpod can retain a volume record when the files it names did not survive.
    # The built-in drivers own NAME/_data below VolumePath. Plugin paths are
    # managed by the plugin and may point outside the engine store.
    volumes = json.loads(podman_output("volume", "ls", "--filter", "driver=local",
                                      "--filter", "driver=image", "--format", "json")) or []
    root = Path(podman_output("info", "--format", "{{.Store.VolumePath}}").strip())
    if not root.is_absolute():
        raise ValueError(f"Expected an absolute Podman volume directory, got {root}")
    repaired = 0
    for volume in volumes:
        if volume["Driver"] not in ("local", "image"):
            continue
        name = volume["Name"]
        path = root / name / "_data"
        if not re.fullmatch(r"[a-zA-Z0-9][a-zA-Z0-9_.-]*", name) or str(path) != volume["Mountpoint"]:
            raise ValueError(f"Unexpected mountpoint for Podman volume {name!r}")
        ensure_directory(root, 0o700, (os.geteuid(), os.getegid()))
        owner = volume.get("UID", 0), volume.get("GID", 0)
        ensure_directory(path.parent, 0o700, owner)
        if ensure_directory(path, 0o755, owner):
            repaired += 1
    if repaired:
        print(f"Restored {repaired} missing Podman volume directories", flush=True)


def remove_leftovers():
    # Only this ordinal uses this store. The Docker API is still closed, so
    # every generated task container here predates this engine start.
    containers = podman_output("ps", "-aq", "--filter", "name=` + giteaTaskNameFilter + `").split()
    containers += podman_output("ps", "-aq", "--filter", "label=" + PROBE_LABEL).split()
    if containers:
        podman_run("rm", "--force", "--ignore", *containers)
        print(f"Removed {len(containers)} leftover Gitea runner containers", flush=True)


def start_container():
    # The engine already ships a static catatonit. A tiny rootfs lets us run
    # the OCI runtime and mount a fresh volume without a registry dependency.
    with tempfile.TemporaryDirectory(prefix="gitea-check-") as rootfs:
        shutil.copy(CATATONIT, Path(rootfs) / "check")
        podman_run("run", "--rm", "--network=none", "--volume", "/probe-volume",
                   "--label", PROBE_LABEL, "--rootfs", rootfs, "/check", "--version")
    print("Podman startup container completed", flush=True)


repair_volumes()
remove_leftovers()
start_container()
`
