# KVM lab

Run from this checkout on an Ubuntu x86_64 host with KVM. Version 1 supports Linux only.

Install the host packages and group membership once:

```
sudo apt-get update
sudo apt-get install qemu-system-x86 qemu-utils libvirt-daemon-system libvirt-clients cloud-image-utils docker.io curl python3 openssh-client
sudo usermod -aG kvm,libvirt,docker "$USER"
sudo systemctl start libvirtd docker
```

Log in again to use the new groups. The script uses passwordless `sudo` for system libvirt and image files.
`up` and `reset` require an existing SSH key at `~/.ssh/id_ed25519`, or `LAB_SSH_KEY` pointing to another existing key.
A forwarded SSH agent also works. Build authorizes exactly one ED25519 public key from
`LAB_SSH_PUBKEY` (`LAB_SSH_PUBLIC_KEY` is also accepted; default `$LAB_SSH_KEY.pub`, or `~/.ssh/id_ed25519.pub`).
If the default file is absent, an agent with exactly one ED25519 key can supply it.
Agent keys are never appended to a selected public key file. Build needs only the public key:
cloud-init provisions the guest, checks SSH and sudo locally, disables itself, and powers off. The script never creates a private key, password, or token.

```
lab/kvm/lab build linux                # once; skips an existing golden image
lab/kvm/lab up linux                   # prints linux.lab <ip> after SSH answers
ssh alice@$(lab/kvm/lab ip linux)
lab/kvm/lab ls [--json]
lab/kvm/lab reset linux                # delete the clone and boot a fresh one
lab/kvm/lab down linux                 # stop and delete the clone
LAB_SSH_PUBKEY=$HOME/id_ed25519.pub lab/kvm/lab build linux --rebuild
                                     # replace golden; requires no guest, private key, or agent
```

Use `ssh -i "$LAB_SSH_KEY"` when using a nondefault key. First direct SSH contact asks to accept the host key.
The script keeps its own known hosts in `lab/.state/kvm/`. It does not edit the host's SSH config.
Exit codes match the lab repo contract (CONTRACT.md): 0 success, 1 failure, 2 usage error. `ls --json` has the same fields,
with one Linux row and an empty `orphan_pids` array. Libvirt owns the QEMU process.
Commands serialize on a checkout lock. Do not run this lab from multiple checkouts at once.
`up` rejects a missing private key, an unreachable agent, or an agent with no identities immediately.
SSH authentication and host key failures report the SSH error. Other SSH failures retry for at most
90 seconds, reporting the last error or a missing DHCP lease. `LAB_SSH_TIMEOUT` can shorten that wait.
Each probe is limited to 3 seconds. A 110-second deadline covers the entire `up` or `reset` command,
including the lock and libvirt calls, with at most 2 more seconds to kill an unresponsive command.
The last SSH error is in `lab/.state/kvm/ssh-error`.

The guest is Ubuntu 24.04 amd64, four vCPUs, 4 GiB RAM, and a 16 GiB root disk.
User `alice` has a locked password, the supplied public SSH key, Bash, and passwordless sudo.
OpenSSH starts at boot. No packages are added to the stock Ubuntu cloud image.
There is no op, harness, toolchain, or guest agent installed by the lab. Cloud-init is disabled after provisioning.

The build checks the download against Ubuntu's HTTPS SHA256SUMS. Downloads live in `lab/images/kvm/`.
The stopped golden image is `/var/lib/libvirt/images/oplab-kvm/golden.qcow2`, mode 0444.
Tests use `linux.qcow2`, a qcow2 overlay backed by golden; reset deletes that overlay.
Only `build --rebuild` replaces golden. Domains are transient, with no autostart or saved memory.
A failed build leaves its guest for inspection; run `down linux`, then retry the build.

The dedicated `oplab-kvm` libvirt NAT network uses bridge `virbr-oplab` and subnet `192.168.247` plus `.0/24` (set `LAB_KVM_SUBNET=<first three parts>` to use another free one).
It provides outbound access and host access to the guest; libvirt blocks unsolicited inbound traffic from outside.
There are no port forwards or physical bridge connections. Wi-Fi, the default route, and tailnet configuration are untouched.
The network remains available after `down`; no guest remains running.
