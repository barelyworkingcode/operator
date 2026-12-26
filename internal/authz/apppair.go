package authz

import (
	"regexp"
	"strings"

	"barelyworkingcode/operator/internal/protocol"
)

// AppPeer is the tailnet identity of a device asking to pair the app.
type AppPeer struct {
	Device, Login, ID string // ID: Tailscale stable node id, required
	Tags              []string
	Shared            bool
}

var humanLabel = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// HumanAdmit reports whether peer is an owner human device on the tailnet: not shared in, with a stable
// node id, exact tag tag:op-human, and hostname human-<label>. Returns the label when admitted.
func HumanAdmit(peer AppPeer) (label string, ok bool, reason string) {
	switch {
	case peer.Shared:
		return "", false, "shared-in device"
	case peer.ID == "":
		return "", false, "no stable device id"
	case len(peer.Tags) != 1 || peer.Tags[0] != protocol.TagHuman:
		return "", false, "not tagged tag:op-human"
	}
	if l, found := strings.CutPrefix(peer.Device, "human-"); found && humanLabel.MatchString(l) {
		return l, true, ""
	}
	return "", false, "a tag:op-human device is named human-<label>"
}

// DirectAdmit reports whether peer may use the chief's tailnet HTTPS page with no sign-in: a device HumanAdmit
// admits, or a non-shared untagged device of login ownerLogin (never when ownerLogin is "") that would pass
// HumanAdmit's other checks, a stable node id and hostname human-<label>.
func DirectAdmit(ownerLogin string, peer AppPeer) (label string, ok bool, reason string) {
	if len(peer.Tags) == 0 {
		switch {
		case ownerLogin == "":
			return "", false, "owner login not set"
		case peer.Login != ownerLogin:
			return "", false, "login is not the owner's"
		}
		peer.Tags = []string{protocol.TagHuman}
	}
	return HumanAdmit(peer)
}

// AppPairAdmit says whether peer may begin an app pairing, and the device label to record.
func AppPairAdmit(ownerLogin string, listed []string, peer AppPeer) (label string, ok bool, reason string) {
	switch {
	case peer.Shared:
		return "", false, "shared-in device"
	case peer.ID == "":
		return "", false, "no stable device id"
	case len(peer.Tags) == 1 && peer.Tags[0] == protocol.TagHuman:
		return HumanAdmit(peer)
	case len(peer.Tags) > 0:
		return "", false, "tagged device"
	case ownerLogin == "":
		return "", false, "owner login not set"
	case peer.Login != ownerLogin:
		return "", false, "login is not the owner's"
	}
	for _, d := range listed {
		if d != "" && strings.EqualFold(d, peer.Device) {
			return strings.ToLower(peer.Device), true, ""
		}
	}
	return "", false, "device not listed"
}
