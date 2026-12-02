package template

import "barelyworkingcode/operator/internal/hosts"

type BehindHost struct {
	Host     string `json:"host"`
	Revision string `json:"revision"`
}

// Behind lists the container hosts made from the named template at another
// revision than the current one, in hosts.json order. It never returns nil.
func Behind(f hosts.File, name, current string) []BehindHost {
	out := []BehindHost{}
	for _, h := range f.Hosts {
		if h.Kind != hosts.KindContainer || h.Container == nil || h.Container.Template != name {
			continue
		}
		if h.Container.TemplateRevision != current {
			out = append(out, BehindHost{h.Name, h.Container.TemplateRevision})
		}
	}
	return out
}
