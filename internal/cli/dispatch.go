package cli

import (
	"barelyworkingcode/operator/internal/cli/base"
	"barelyworkingcode/operator/internal/cli/link"

	"encoding/json"
	"errors"
	"fmt"
	"barelyworkingcode/operator/internal/client"
	"io"
	"strings"
	"time"

	"barelyworkingcode/operator/internal/telemetry"
)

func Run(args []string, stdout, stderr io.Writer, deps base.Deps) int {
	start := time.Now()
	trace := telemetry.NewTrace()
	asJSON, args := splitJSON(args)
	verbs := Verbs(deps)
	client.SetAmbient(link.AmbientProof(deps))
	client.SetAmbientToken(link.AmbientToken(deps))

	res, err := dispatch(verbs, args, asJSON, trace)
	err = offerLogin(deps, verbs, args, asJSON, trace, stderr, &res, err)
	code, entry := base.CodeOK, telemetry.Entry{Level: "info", Msg: "command ok", Status: "ok"}
	var e *base.Error
	if err != nil {
		e = asError(err)
		code = e.Code
		entry = telemetry.Entry{Level: "error", Msg: "command failed", Status: "error", Error: e.Message}
	}
	entry.Time, entry.Op, entry.Trace = start, opName(verbs, args), trace
	entry.DurationMS = time.Since(start).Milliseconds()

	var warnings []string
	if lerr := deps.Logger.Log(entry); lerr != nil {
		warnings = []string{fmt.Sprintf("cannot write the command log: %v", lerr)}
	}

	if _, only := res.Data.(interface{ JSONLinesOnly() }); asJSON && only && e == nil {
		// The verb wrote its own lines to stdout (op topic log); no closing document follows.
		return code
	}
	if asJSON {
		var doc any = res.Data
		if e != nil {
			doc = e
		}
		b, jerr := withTrace(doc, trace, warnings)
		if jerr != nil {
			return base.CodeFailed
		}
		if _, werr := stdout.Write(b); werr != nil {
			return base.CodeFailed
		}
		if e == nil && res.Exit != 0 {
			return res.Exit
		}
		return code
	}
	for _, w := range warnings {
		fmt.Fprintf(stderr, "op: warning: %s\n", w)
	}
	if e != nil {
		if list := listing(deps, trace, verbs, args); list != "" {
			fmt.Fprintf(stderr, "op: %s\n%shint: %s\n", e.Message, list, e.Hint)
		} else {
			e.WriteText(stderr)
		}
		fmt.Fprintf(stderr, "trace: %s\n", trace)
		return code
	}
	if _, werr := io.WriteString(stdout, res.Text); werr != nil {
		return base.CodeFailed
	}
	if res.Exit != 0 {
		return res.Exit
	}
	return code
}

func opName(verbs []base.Verb, args []string) string {
	if len(args) == 0 {
		return "none"
	}
	verb := verbName(args[0])
	for _, v := range verbs {
		if v.Name != verb {
			continue
		}
		if len(args) > 1 && len(v.Subs) > 0 {
			if _, ok := v.Sub(args[1]); ok {
				return v.Name + "." + opName(v.Subs, args[1:])
			}
		}
		return v.Name
	}
	return "unknown"
}

// listing prints the children of the deepest command given without a sub-verb.
func listing(deps base.Deps, trace string, verbs []base.Verb, args []string) string {
	if !needsListing(verbs, args) {
		return ""
	}
	return listingOf(scopeVerbs(deps, trace, verbs), args)
}

func needsListing(verbs []base.Verb, args []string) bool {
	if len(args) == 0 {
		return true
	}
	for _, v := range verbs {
		if v.Name != args[0] {
			continue
		}
		if len(args) == 1 && len(v.Subs) > 0 {
			return true
		}
		if len(args) > 1 && len(v.Subs) > 0 {
			return needsListing(v.Subs, args[1:])
		}
	}
	return false
}

func listingOf(verbs []base.Verb, args []string) string {
	if len(args) == 0 {
		return verbListText(verbs)
	}
	for _, v := range verbs {
		if v.Name != args[0] {
			continue
		}
		if len(args) == 1 && len(v.Subs) > 0 {
			return subListText(v)
		}
		if len(args) > 1 && len(v.Subs) > 0 {
			return listingOf(v.Subs, args[1:])
		}
	}
	return ""
}

// Appending to the encoded bytes keeps the document's field order.
func withTrace(doc any, trace string, warnings []string) ([]byte, error) {
	b, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	if len(b) < 2 || b[0] != '{' || b[len(b)-1] != '}' {
		return nil, fmt.Errorf("document is not a JSON object")
	}
	extra := map[string]any{"trace": trace}
	if len(warnings) > 0 {
		extra["warnings"] = warnings
	}
	tail, err := json.Marshal(extra)
	if err != nil {
		return nil, err
	}
	// map keys encode sorted, so trace precedes warnings.
	out := b[:len(b)-1]
	if len(b) > 2 {
		out = append(out, ',')
	}
	out = append(out, tail[1:]...)
	return append(out, '\n'), nil
}

func splitJSON(args []string) (bool, []string) {
	found := false
	rest := make([]string, 0, len(args))
	for i, a := range args {
		if a == "--" {
			rest = append(rest, args[i:]...)
			break
		}
		if a == base.JSONFlag.Name {
			found = true
			continue
		}
		rest = append(rest, a)
	}
	return found, rest
}

func asError(err error) *base.Error {
	if e, ok := err.(*base.Error); ok {
		return e
	}
	return base.Failed("run: op help", "%v", err)
}

func verbName(arg string) string {
	if arg == "--version" {
		return "version"
	}
	return arg
}

// path ("mockups", "secret scan") -> hint shown in place of "run: op help".
// Nothing in the map runs; it only names the replacement.
var retired = map[string]string{
	"host":                   "run: op container <sub-verb>; see op help container",
	"project revoke":         "run: op project grant rm <project> <mcp>",
	"project grants":         "run: op project grant ls <project>",
	"project grant *":        "run: op project grant add <project> <mcp>",
	"ls":                     "run: op node ls",
	"refusals":               "run: op node refusals",
	"mockup":                 "run: op page mockup <slug>",
	"login":                  "run: op owner login (op owner status for --status)",
	"passkey":                "run: op owner passkey, or op owner recovery --new",
	"approve":                "run: op owner approve [<id>]",
	"topic show --log":       "run: op topic log <id>",
	"unpair":                 "run: op pair rm <a> <b>",
	"pairs":                  "run: op pair ls",
	"pair *":                 "run: op pair add <a> <b>",
	"chief start":            "run: op start chief",
	"chief init":             "run: op chief set",
	"mockups":                "the page lists mockups; open one with: op page mockup <slug>",
	"clear":                  "run: op kill <session>",
	"events":                 "run: op wait <session> or op ps",
	"project ask":            "run: op send <session> <message>, or op project launch <project> <message>",
	"secret scan":            "nothing replaces secret scan",
	"run":                    "run: op start <host> <tool> ... --attach",
	"watch":                  "run: op peek <session> --follow",
	"asset":                  "run: op assets <session> <id> [-o file]",
	"page open":              "run: op page link --open",
	"secret replace":         "run: op secret add <name> --replace",
	"node install":           "run: scripts/node-setup.sh --no-join (install only) or scripts/node-setup.sh (install and join)",
	"node uninstall":         "remove the service file by hand: docs/CLI.md, Node setup",
	"topic reset":            "nothing replaces topic reset; the message cap is gone",
	"start --worktree":       "workers clone or branch inside their own folder or box",
	"kill --remove-worktree": "workers clone or branch inside their own folder or box",
}

func retiredHint(path, fallback string) string {
	if h, ok := retired[path]; ok {
		return h
	}
	return fallback
}

func dispatch(verbs []base.Verb, args []string, asJSON bool, trace string) (base.Result, error) {
	if len(args) == 0 {
		return base.Result{}, base.Usage("run: op help", "no verb given")
	}
	verb := verbName(args[0])
	for _, v := range verbs {
		if v.Name == verb {
			return dispatchVerb(v, args[1:], v.Name, asJSON, trace)
		}
	}
	return base.Result{}, base.Usage(retiredHint(verb, "run: op help"), "unknown verb")
}

func dispatchVerb(v base.Verb, args []string, name string, asJSON bool, trace string) (base.Result, error) {
	if len(v.Subs) > 0 {
		if len(args) == 0 {
			return base.Result{}, base.Usage("run: op help "+name, "no sub-verb given for %s", name)
		}
		sub, ok := v.Sub(args[0])
		if !ok {
			return base.Result{}, base.Usage(retiredHint(name+" "+args[0], retiredHint(name+" *", "run: op help "+name)), "op %s: unknown sub-verb", name)
		}
		return dispatchVerb(sub, args[1:], name+" "+sub.Name, asJSON, trace)
	}
	call, err := base.Parse(v, args, name)
	if err != nil {
		return base.Result{}, retiredFlagHint(err, args, name)
	}
	call.JSON, call.Trace = asJSON, trace
	return v.Handler(call)
}

// retiredFlagHint swaps the hint of a parse error for the retired row "<verb path> <flag>" when the command line holds such a flag.
func retiredFlagHint(err error, args []string, path string) error {
	var be *base.Error
	if !errors.As(err, &be) {
		return err
	}
	for _, a := range args {
		name, _, _ := strings.Cut(a, "=")
		if h, ok := retired[path+" "+name]; ok {
			return &base.Error{Message: be.Message, Hint: h, Code: be.Code}
		}
	}
	return err
}
