# Cloud Hypervisor Host Setup (`lab/cloudhv`)

Idempotent, fail-closed Linux KVM host provisioning, rollback, rootless `buildah` + `mke2fs -d` rootfs builder, and verification suite for operator Cloud Hypervisor microVMs (`#2280` / `#2282`).

## Artifacts & Provenance

All installed binaries and guest kernels are downloaded over HTTPS and verified against their GitHub release asset SHA-256 digests before atomic installation (`/usr/local/share/cloud-hypervisor/MANIFEST`):

| Artifact | Version / Tag | Published | SHA-256 (GitHub release asset digest) | Install Path |
|---|---|---|---|---|
| `cloud-hypervisor-static` | `v55.0` | — | `ce7133bf535ed5a4e2a63ea1f26025445a5b1241f73ddfb81ff2fbcb2e803a59` | `/usr/local/bin/cloud-hypervisor` |
| `ch-remote-static` | `v55.0` | — | `2a77651c6a628a5a0edf9ec07b79a2996104577662489ec670ae65511f17ba69` | `/usr/local/bin/ch-remote` |
| `vmlinux-x86_64` | `ch-release-v7.2.8-20261125` | `2026-11-25T13:58:17Z` | `77690853bc1ebe56aa316e602c3b98f8cbb708c280980d90c4e4d00169ae15e4` | `/usr/local/share/cloud-hypervisor/vmlinux` |

Release URLs:
- Cloud Hypervisor: https://github.com/cloud-hypervisor/cloud-hypervisor/releases/tag/v55.0
- Guest kernel: https://github.com/cloud-hypervisor/linux/releases/tag/ch-release-v7.2.8-20261125

## Security Architecture

- **No sysctl relaxation**: `kernel.apparmor_restrict_unprivileged_userns` stays `1` (asserted, never modified), and `net.ipv4.ip_forward` is asserted to be `1` (never persisted or modified; fails closed if `0`). No `/etc/sysctl.d/*` file is created.
- **Scoped buildah AppArmor profile**: On Ubuntu 26.04, the distro-managed `/etc/apparmor.d/buildah` profile is preserved untouched. On hosts lacking it, `setup-host.sh` installs a managed buildah-only profile at `/etc/apparmor.d/op-buildah-userns`. Generic `unshare -Ur` remains blocked.
- **Isolated bridge & persistent TAP pool**:
  - Bridge `op-vm-br0` (`10.77.0.1/24`), IPv6 disabled per-device right after creation.
  - Persistent single-queue TAP pool `op-vm-tap0`..`op-vm-tap7` owned by `OPVM_USER` (zero `CAP_NET_ADMIN` required at VM launch), mastered to `op-vm-br0` with `bridge link set dev <tap> isolated on`.
  - Deterministic IP/MAC map in `/etc/op-vm/pool.conf` (`op-vm-tapN` -> `10.77.0.$((10+N))/24`, MAC `02:77:00:00:00:<hex>`).
  - NetworkManager drop-in `/etc/NetworkManager/conf.d/90-op-vm-unmanaged.conf` using `unmanaged-devices+=` (preserving existing drop-ins such as `10-ubuntu-fan.conf`), reloaded via `nmcli general reload conf` (never restarts NetworkManager, docker, or libvirtd).
- **Two independent fail-closed `nftables` seal layers (`/etc/nftables.d/op-vm.nft`)**:
  - `table bridge op_vm_l2` (L2 `prerouting` priority `-200`): independently drops IPv4 to `@blocked_v4` (host, LAN, RFC1918, CGNAT, link-local, loopback) and `@blocked_wan_v4` for all `op-vm-tap*` ports (protecting host `INPUT` even if `inet op_vm` is absent), binds each `op-vm-tapN` to its exact `(MAC, IPv4)` for IPv4 and ARP to `10.77.0.1`, and ends with a catch-all `iifname "op-vm-tap*" counter drop`. `setup-host.sh` refuses `OPVM_TAP_COUNT` or `OPVM_USER` changes without a rollback first.
  - `table inet op_vm`:
    - `input` (`priority filter - 10`): drops 100% of IP traffic from `op-vm-br0` to the host. Host<->guest communication uses `AF_VSOCK` exclusively.
    - `forward` (`priority filter - 10`): drops IPv6, non-pool sources, bridge hairpins, local/broadcast/multicast/anycast, RFC1918, CGNAT (`100.64.0.0/10`), link-local (`169.254.0.0/16`), invalid conntrack, and `@blocked_wan_v4`. Stamps validated egress with `meta mark 0x0f7a` and `ct mark 0x0f7a`.
    - `postrouting`: masquerades only `0x0f7a`-marked pool egress.
  - **Fail-closed `DOCKER-USER` coexistence**: Only tagged rules (`--comment op-vm-fwd`) matching `-m mark --mark 0x0f7a` (egress) and `-m connmark --mark 0x0f7a` (return) are inserted into `DOCKER-USER`. If `table inet op_vm` is ever absent, `table bridge op_vm_l2` continues blocking host/LAN/RFC1918/WAN-hairpin at L2 while Docker's `FORWARD policy drop` blocks internet egress.
- **Unprivileged VMM hardening**: VMs launch as unprivileged `OPVM_USER` (zero Linux capabilities), with `--seccomp true` (Seccomp filter mode on VMM threads) and `--landlock`, and sockets in a `0700` directory under `$XDG_STATE_HOME/op-cloudhv` (never `/tmp`).

## Residual Risk: Dynamic WAN IP & NAT Hairpin

During verification on the Linux lab host, probing the router's public WAN IPv4 revealed NAT hairpinning/reflection on TCP port 80 into the LAN. `/usr/local/sbin/op-vm-wan-refresh` updates `blocked_wan_v4` in both `inet op_vm` and `bridge op_vm_l2` at `op-vm-net-setup` and every 10 minutes via `op-vm-wan-refresh.timer` (logging a warning if the lookup fails). Between ISP WAN IP rotation and the next timer tick (up to ~10 min), a rotated WAN IP could briefly be reachable via NAT reflection unless hairpin NAT is disabled on the router.

## Usage

```bash
# 1. Provision host (idempotent)
sudo ./setup-host.sh

# 2. Verify end-to-end as unprivileged user (rootless build, 2-VM boot, vsock, sealing)
./verify.sh

# 2b. Include opt-in dual-layer fail-closed test (refuses if any other CHV VM is running)
FAILCLOSED_TEST=1 ./verify.sh

./build-rootfs.sh --containerfile /path/to/template.Containerfile --context /path/to/context

./build-rootfs.sh --containerfile Containerfile.worker-vm --context . --build-arg BASE=localhost/op-worker:s0 --tag localhost/op-worker-vm:s0
./spike.sh --image "$XDG_STATE_HOME/op-cloudhv/images/template.ext4" --boots 10 [--tsnet]

# 4. Exact rollback (refuses if managed.marker absent or VMs running)
sudo ./rollback-host.sh
```
