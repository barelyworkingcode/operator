package peernet

// Plain is optional: a network whose connections never leave this machine, so a listener on it needs no TLS and
// no certificate. A network without it is served over TLS or not at all.
type Plain interface {
	// PlainName is the name the node answers to on this network, "" before it is up.
	PlainName() string
}
