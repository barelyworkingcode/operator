package authz

import "strings"

// The modes of the page's tailnet sign-in.
const (
	TailnetRequire = "require"
)

type TailnetPolicy struct {
	Mode       string
	Devices    []string
	OwnerLogin string
}

type TailnetPeer struct {
	Device, Login string
	Tags          []string
	Shared        bool
}

// TailnetAdmit is true only for an untagged, not shared-in device with the owner's login whose name is listed.
// reason is "" when ok, else why the device is refused.
func TailnetAdmit(p TailnetPolicy, peer TailnetPeer) (ok bool, reason string) {
	switch {
	case p.Mode != TailnetRequire:
		return false, "mode off"
	case len(p.Devices) == 0:
		return false, "no devices listed"
	case p.OwnerLogin == "":
		return false, "owner login not set"
	case len(peer.Tags) > 0:
		return false, "tagged device"
	case peer.Shared:
		return false, "shared-in device"
	case peer.Login != p.OwnerLogin:
		return false, "login is not the owner's"
	}
	for _, d := range p.Devices {
		if d != "" && strings.EqualFold(d, peer.Device) {
			return true, ""
		}
	}
	return false, "device not listed"
}
