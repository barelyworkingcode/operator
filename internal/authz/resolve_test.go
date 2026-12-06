package authz_test

import (
	"testing"

	"barelyworkingcode/operator/internal/authz"
	"barelyworkingcode/operator/internal/protocol"
	"barelyworkingcode/operator/internal/telemetry"
)

type shellSessions struct{ terminal bool }

func (f shellSessions) GUIDOf(string) (guid, role string, terminal, held bool) {
	return "g", protocol.RoleChief, f.terminal, true
}
func (shellSessions) StarterOf(string) string { return "" }

type shellOwner struct{}

func (shellOwner) HoldsPasskey() bool                              { return true }
func (shellOwner) UseLogin(string) bool                            { return true }
func (shellOwner) UsePeerLogin(string, string) bool                { return false }
func (shellOwner) Verify(string) (kind, guid, jti string, ok bool) { return "", "", "", false }
func (shellOwner) Boot() string                                    { return "boot" }
func (shellOwner) SessionLogin(guid string) (string, bool)         { return "j-shell", guid == "g" }

func TestResolveShellLogin(t *testing.T) {
	for _, tc := range []struct {
		name     string
		terminal bool
		want     authz.Proof
	}{
		{"terminal shell", true, authz.Proof{Kind: authz.ProofLogin, JTI: "j-shell", Shell: true}},
		{"agent adapter", false, authz.Proof{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := authz.New(authz.Options{Logger: telemetry.Unavailable(nil), Sessions: shellSessions{tc.terminal}, Owner: shellOwner{}})
			base := protocol.Caller{Carrier: "pipe", Role: protocol.RoleChief, Session: "shell1"}
			c, p := m.Resolve(base, protocol.Hello{Session: "shell1"})
			if p != tc.want || c.Proof != tc.want.Kind {
				t.Fatalf("proof=%+v caller.proof=%q, want %+v", p, c.Proof, tc.want)
			}
		})
	}
}
