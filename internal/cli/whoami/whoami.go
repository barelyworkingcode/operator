package whoami

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"fmt"
)

type whoamiDoc struct {
	Role    string `json:"role"`
	Session string `json:"session"`
	GUID    string `json:"guid"`
}

func Verb(deps base.Deps) base.Verb {
	return base.Verb{
		Name:    "whoami",
		Summary: "show who the local node thinks this op is",
		Usage:   "op whoami [--json]",
		Handler: func(c base.Call) (base.Result, error) {
			session, err := link.SessionEnv(deps)
			if err != nil {
				return base.Result{}, err
			}
			conn, err := link.ConnectSelf(deps, c.Trace, session)
			if err != nil {
				return base.Result{}, err
			}
			defer conn.Close()
			who := conn.Hello.Caller
			doc := whoamiDoc{Role: who.Role, Session: who.Session, GUID: who.GUID}
			return base.Result{Text: fmt.Sprintf("role: %s\nsession: %s\nguid: %s\n",
				none(doc.Role), none(doc.Session), none(doc.GUID)), Data: doc}, nil
		},
	}
}

func none(s string) string {
	if s == "" {
		return "none"
	}
	return s
}
