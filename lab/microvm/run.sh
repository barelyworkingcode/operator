#!/usr/bin/env bash
# Boot the guest as a QEMU microvm (no PCI, no BIOS): direct kernel, virtio-mmio disk and net. ssh on 127.0.0.1:2222.
# Usage: run.sh <workdir> [extra qemu args, e.g. -daemonize]
set -euo pipefail
W=${1:?workdir}; shift
KVER=$(uname -r)
exec qemu-system-x86_64 -machine microvm,accel=kvm,pit=off,pic=off,rtc=on -cpu host -smp "${VM_CPUS:-12}" -m "${VM_MEM:-20G}" \
  -nodefaults -no-user-config -nographic -serial "file:$W/console.log" \
  -kernel "$W/vmlinuz" -append "console=ttyS0 root=/dev/vda1 rootfstype=ext4 rw net.ifnames=0 ds=nocloud i8042.noaux" \
  -drive "id=root,file=$W/disk.qcow2,format=qcow2,if=none,cache=unsafe" -device virtio-blk-device,drive=root \
  -netdev user,id=n0,hostfwd=tcp:127.0.0.1:2222-:22 -device virtio-net-device,netdev=n0 \
  -device virtio-rng-device -pidfile "$W/qemu.pid" "$@"
