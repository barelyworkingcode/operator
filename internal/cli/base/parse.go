package base

import "strings"

func Parse(v Verb, args []string, path string) (Call, error) {
	hint := "run: op help " + path
	call := Call{Flags: map[string]string{}, Lists: map[string][]string{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			call.Args = append(call.Args, args[i+1:]...)
			break
		}
		if !strings.HasPrefix(a, "-") || a == "-" {
			call.Args = append(call.Args, a)
			continue
		}
		name, val, hasVal := strings.Cut(a, "=")
		if name == JSONFlag.Name {
			return call, Usage(hint, "flag %s takes no value", name)
		}
		f, ok := v.flag(name)
		if !ok {
			return call, Usage(hint, "op %s: unknown flag", path)
		}
		switch {
		case f.Value == "" && hasVal:
			return call, Usage(hint, "flag %s takes no value", name)
		case f.Value != "" && !hasVal:
			if i+1 >= len(args) {
				return call, Usage(hint, "flag %s needs a value <%s>", name, f.Value)
			}
			i++
			val = args[i]
		}
		call.Flags[name] = val
		if f.Repeat {
			call.Lists[name] = append(call.Lists[name], val)
		}
	}
	for n, arg := range v.Args {
		if arg.Required && n >= len(call.Args) {
			return call, Usage(hint, "missing argument <%s>", arg.Name)
		}
	}
	variadic := len(v.Args) > 0 && v.Args[len(v.Args)-1].Variadic
	if !variadic && len(call.Args) > len(v.Args) {
		return call, Usage(hint, "op %s: unexpected argument", path)
	}
	return call, nil
}
