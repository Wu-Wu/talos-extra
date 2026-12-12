# Build Talos Linux installer image

Builds a `nocloud` Talos installer image with the system extensions listed
in `bin/build-installer.sh` (util-linux-tools, iscsi-tools, qemu-guest-agent
and the custom meminfo-service) and pushes it to the private registry as
`harbor.v.zyxmasta.net/talos/pve-iris:<VERSION>`.

## Prerequisites

- Docker daemon running (the imager and extension images are pulled on
  demand);
- for the push step: `docker login harbor.v.zyxmasta.net` with an account
  allowed to push `talos/pve-iris`; skip pushing entirely with `--no-push`;
- no sudo required; the build runs on both Linux and macOS (amd64 builds on
  Apple Silicon run the amd64 imager under emulation).

## Usage

```bash
bin/build-installer.sh                  # build v1.13.13 and push
bin/build-installer.sh v1.13.13         # explicit Talos version
bin/build-installer.sh v1.13.13-r1      # image revision of v1.13.13
bin/build-installer.sh --no-push        # build only, do not touch the registry
bin/build-installer.sh --arch arm64     # arm64 installer
bin/build-installer.sh --help           # all flags
```

Flags: `--arch amd64|arm64`, `--no-push`, `--force` (overwrite an existing
target tag), `--out-dir DIR` (default `/tmp/out`), `-h/--help`.
`PVTHUB_REGISTRY` (the externally reachable registry interface, used by CI),
`REGISTRY`, `REPOSITORY` and `MEMINFO_SOURCES` (whitespace-separated
meminfo-service extension registries, the first pullable one wins; default
`${REGISTRY}/talos/meminfo-service`) can be overridden via environment.
Pushing to an existing tag is refused unless `--force` is given.

## Updating versions

- Talos version: pass it as the script argument; pick the newest release from
  <https://github.com/siderolabs/talos/releases>. A `-rN` suffix (e.g.
  `v1.13.13-r1`) tags an image revision on top of the same Talos build -
  use it instead of overwriting a published tag.
- Extensions: every extension is pinned by manifest-list digest, not by tag
  alone. Tags are mutable upstream: the retagged `iscsi-tools:v0.2.0`
  (built against a newer base needing `libcrypto.so.4`) broke iSCSI on
  Talos v1.13 nodes. After a Talos version bump, regenerate the digests
  from the official set of that release:
  `C=$(docker create --entrypoint /bin/false ghcr.io/siderolabs/extensions:v<ver>); docker cp "$C:/image-digests" . && docker rm -f "$C"` -
  then take the `iscsi-tools` / `util-linux-tools` / `qemu-guest-agent`
  lines. The same procedure applies to the custom meminfo-service pin once
  it is rebuilt for the new version.

## Example output

```text
$ bin/build-installer.sh
Building installer image harbor.v.zyxmasta.net/talos/pve-iris:v1.13.13 (arch: amd64)...
...
    NAME               VERSION   AUTHOR
    util-linux-tools   2.42.2    Sidero Labs
    iscsi-tools        v0.2.0    Sidero Labs
    qemu-guest-agent   11.0.2    Markus Reiter
    meminfo-service    v0.1.5    Wu-Wu
...
installer container image ready
output asset path: /out/installer-amd64.tar
Installer tar ready: /tmp/out/installer-amd64.tar
Pushing installer image to registry...
Loaded image tag in tar: ghcr.io/siderolabs/installer-base:v1.13.13
...
Pushed digest: harbor.v.zyxmasta.net/talos/pve-iris@sha256:...
Image available at: harbor.v.zyxmasta.net/talos/pve-iris:v1.13.13
Usage:
$ talosctl -n node_name upgrade -i harbor.v.zyxmasta.net/talos/pve-iris:v1.13.13
```
