#!/usr/bin/env bash
# Build the microvm guest disk: Ubuntu 24.04 cloud image + Docker + Go, then host kernel modules.
# Usage: build.sh <workdir>   (workdir holds base.img, disk.qcow2, key, vmlinuz; delete it when done)
set -euo pipefail
W=${1:?workdir}; D=$(cd "$(dirname "$0")" && pwd)
GOVER=$(awk '/^go /{print $2}' "$D/../../go.mod")
KVER=$(uname -r)
mkdir -p "$W"; cd "$W"
[ -f base.img ] || curl -fsSL -o base.img https://cloud-images.ubuntu.com/noble/current/noble-server-cloudimg-amd64.img
[ -f key ] || ssh-keygen -q -t ed25519 -N '' -f key
# The host kernel is root-only; copy it once. Its virtio, ext4 and serial drivers are built in, so no initrd is needed.
[ -f vmlinuz ] || { sudo cp "/boot/vmlinuz-$KVER" vmlinuz; sudo chown "$USER" vmlinuz; }
rm -f disk.qcow2; qemu-img create -q -f qcow2 -F qcow2 -b base.img disk.qcow2 60G
sed -e "s|@PUBKEY@|$(cat key.pub)|" -e "s|@GOVER@|$GOVER|" "$D/user-data.tmpl" > user-data
printf 'instance-id: spike\nlocal-hostname: microvm\n' > meta-data
cloud-localds seed.img user-data meta-data
# Stage 1: provision under ordinary q35 + KVM (cloud-init needs PCI/ACPI-free nothing special; this is the slow one-time step).
qemu-system-x86_64 -machine q35,accel=kvm -cpu host -smp 8 -m 8G -nographic \
  -drive file=disk.qcow2,if=virtio -drive file=seed.img,if=virtio,format=raw \
  -netdev user,id=n0 -device virtio-net-pci,netdev=n0 > provision.log 2>&1
# Stage 2: boot the new disk once more and copy the host's kernel modules so overlay, bridge, veth and netfilter load.
"$D/run.sh" "$W" -daemonize
"$D/vm-ssh.sh" "$W" 'true'
rsync -a --rsync-path='sudo rsync' -e "ssh -i $W/key -p 2222 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null" \
  "/lib/modules/$KVER" lab@127.0.0.1:/lib/modules/
"$D/vm-ssh.sh" "$W" "sudo depmod $KVER && sudo modprobe overlay br_netfilter veth nf_tables nft_chain_nat xt_MASQUERADE xt_addrtype iptable_nat iptable_filter && sudo systemctl reset-failed docker; sudo systemctl restart docker && docker info --format '{{.Driver}}'"
"$D/vm-ssh.sh" "$W" 'sudo poweroff' || true
