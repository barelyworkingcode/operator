package base

type Arg struct {
	Name     string `json:"name"`
	Summary  string `json:"summary"`
	Required bool   `json:"required"`
	Variadic bool   `json:"variadic,omitempty"`
}

type Flag struct {
	Name    string `json:"name"`
	Value   string `json:"value,omitempty"`
	Summary string `json:"summary"`
	Repeat  bool   `json:"repeat,omitempty"`
}

type Result struct {
	Text string
	Data any
	Exit int // a non-zero exit code of a successful call: the command op ran, not op itself
}

type Call struct {
	Args  []string
	Flags map[string]string
	Lists map[string][]string // every value of a Repeat flag, in order
	JSON  bool                // --json was given
	Trace string              // the trace id of this command's log line
}

type Verb struct {
	Name    string
	Summary string
	Usage   string
	Args    []Arg
	Flags   []Flag
	Handler func(Call) (Result, error)
	Subs    []Verb // a verb with Subs has no Handler of its own
	Hidden  bool   // left out of help lists; still dispatched and still has its own help
}

var JSONFlag = Flag{Name: "--json", Summary: "write one JSON document to stdout, on success and on failure"}

func (v Verb) flag(name string) (Flag, bool) {
	for _, f := range v.Flags {
		if f.Name == name {
			return f, true
		}
	}
	return Flag{}, false
}

func (v Verb) Sub(name string) (Verb, bool) {
	for _, s := range v.Subs {
		if s.Name == name {
			return s, true
		}
	}
	return Verb{}, false
}
