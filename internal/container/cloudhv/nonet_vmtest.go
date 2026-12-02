//go:build vmtest

package cloudhv

// noNet disables the buildah and TAP-pool checks and records Network: false on Create
// so nested-KVM lifecycle tests can boot a VM without root, buildah, or TAPs.
const noNet = true
