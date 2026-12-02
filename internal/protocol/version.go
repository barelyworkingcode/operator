package protocol

import (
	"fmt"
	"strconv"
)

// Link-time stamps: a build can carry an older protocol version.
var stampProto, stampMinProto = "10", "9"

type Version struct {
	Proto    int `json:"proto"`
	MinProto int `json:"min_proto"`
}

func Current() (Version, error) {
	proto, err := parseStamp("stampProto", stampProto)
	if err != nil {
		return Version{}, err
	}
	minProto, err := parseStamp("stampMinProto", stampMinProto)
	if err != nil {
		return Version{}, err
	}
	return Version{Proto: proto, MinProto: minProto}, nil
}

// Accepts reports whether the host that holds v takes a caller that speaks peer.
func (v Version) Accepts(peer Version) bool { return peer.Proto >= v.MinProto }

func parseStamp(name, value string) (int, error) {
	n, err := strconv.Atoi(value)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("protocol version stamp %s=%q is not a non-negative integer", name, value)
	}
	return n, nil
}
