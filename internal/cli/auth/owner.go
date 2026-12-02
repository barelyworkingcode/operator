package auth

import (
	"context"
	"fmt"

	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"
	"barelyworkingcode/operator/internal/hosts"
	"barelyworkingcode/operator/internal/owner"
)

// OwnerVerb is op owner: everything about the owner's own login, passkeys and yes.
func OwnerVerb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "owner",
		Summary: "log in as the owner, add a passkey, renew the recovery code, and answer asks",
		Usage:   "op owner login|status|passkey|recovery|approve ...",
		Subs: []base.Verb{
			loginSub(deps),
			statusSub(deps),
			passkeySub(deps),
			recoverySub(deps),
			approveSub(deps),
		},
	}
}

func statusSub(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "status",
		Summary: "report whether this caller holds a login and when it ends",
		Usage:   "op owner status [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			conn, err := link.ConnectLocal(context.Background(), deps, c.Trace)
			if err != nil {
				return base.Result{}, err
			}
			defer conn.Close()
			var st owner.LoginStatus
			if err := conn.Call(context.Background(), "login.status", struct{}{}, &st); err != nil {
				return base.Result{}, link.NodeCallError(hosts.Local, err)
			}
			text := "not logged in\n"
			if st.LoggedIn {
				text = fmt.Sprintf("Logged in until %s (at most until %s).\n", st.ExpiresAt, st.HardExpiresAt)
			}
			if st.Hint != "" {
				text += "No recovery code. " + st.Hint + "\n"
			}
			return base.Result{Text: text, Data: st}, nil
		},
	}
}
