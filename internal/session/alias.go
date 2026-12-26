package session

import (
	"fmt"
	"sort"

	"barelyworkingcode/operator/internal/protocol"
)

// ChiefAlias names the live chief of staff session in send, wait and ask --to.
const ChiefAlias = "chief"

// lookupTarget is Lookup, except that ChiefAlias resolves to the live chief. Lookup itself never
// takes the alias, so a caller's role never follows it.
func (m *Manager) lookupTarget(name string) (*Record, Running, error) {
	if name != ChiefAlias {
		return m.Lookup(name)
	}
	m.mu.Lock()
	rec := m.liveChiefLocked()
	m.mu.Unlock()
	if rec == nil {
		return nil, nil, noChief()
	}
	return m.Lookup(rec.Name())
}

// resolveChiefAlias is the session a request naming ChiefAlias reaches: a session literally named
// ChiefAlias first, else the live chief, else, when allowEnded, the root chief that ended last (the
// first name of equal times). Any other name, or no match, comes back unchanged.
func (m *Manager) resolveChiefAlias(name string, allowEnded bool) string {
	if name != ChiefAlias {
		return name
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, err := m.entry(ChiefAlias); err == nil {
		return name
	}
	if rec := m.liveChiefLocked(); rec != nil {
		return rec.Name()
	}
	if !allowEnded {
		return name
	}
	names, err := m.folderNames()
	if err != nil {
		return name
	}
	var last *Record
	for _, n := range names {
		e, err := m.entry(n)
		if err != nil {
			continue
		}
		meta, st := e.rec.Meta(), e.rec.Status()
		if meta.Role != SessionRoleChief || meta.LeadOf != "" || !st.State.Ended() {
			continue
		}
		if last == nil || st.Since.After(last.Status().Since) {
			last = e.rec
		}
	}
	if last == nil {
		return name
	}
	return last.Name()
}

// liveChiefLocked is the earliest created session with role operator, not a topic's lead, that has not ended, or nil.
// The caller holds m.mu.
func (m *Manager) liveChiefLocked() *Record {
	names, err := m.folderNames()
	if err != nil {
		return nil
	}
	var recs []*Record
	for _, name := range names {
		if e, err := m.entry(name); err == nil {
			recs = append(recs, e.rec)
		}
	}
	return pickChief(recs)
}

// nodeRoles is the hello roles this manager adds: the chief role while a live chief is loaded.
// It reads memory only, because hello runs on every connection.
func (m *Manager) nodeRoles() []string {
	m.mu.Lock()
	names := make([]string, 0, len(m.entries))
	for name, e := range m.entries {
		if !e.killing {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	recs := make([]*Record, len(names))
	for i, name := range names {
		recs[i] = m.entries[name].rec
	}
	m.mu.Unlock()
	if pickChief(recs) == nil {
		return nil
	}
	return []string{protocol.NodeRoleChief}
}

// pickChief is the earliest created record with role operator, not a topic's lead, that has not ended, or nil. The
// first of equal times wins, so recs come in name order.
func pickChief(recs []*Record) *Record {
	var chief *Record
	for _, rec := range recs {
		meta := rec.Meta()
		if meta.Role != SessionRoleChief || meta.LeadOf != "" || rec.Status().State.Ended() {
			continue
		}
		if chief == nil || meta.CreatedAt.Before(chief.Meta().CreatedAt) {
			chief = rec
		}
	}
	return chief
}

// NoChiefMessage is the answer of a node that holds no live chief; the CLI recognises it by this text.
const NoChiefMessage = "no chief session is running on this node"

func noChief() *protocol.Error {
	return &protocol.Error{
		Code:    protocol.CodeNotFound,
		Message: NoChiefMessage,
		Hint:    "run: op start chief, or resume an ended chief: op ps, then op resume <session>",
	}
}

// chiefHeld is the refusal of a second live chief. resuming is the ended session being resumed,
// or nil for a start.
func chiefHeld(holder *Record, resuming *Record) *protocol.Error {
	h := "local/" + holder.Name()
	if resuming != nil {
		return &protocol.Error{
			Code:    protocol.CodeExists,
			Message: fmt.Sprintf("cannot resume local/%s: %s already holds the chief role", resuming.Name(), h),
			Hint:    fmt.Sprintf("stop it first: op stop %s, then op resume local/%s", h, resuming.Name()),
		}
	}
	return &protocol.Error{
		Code:    protocol.CodeExists,
		Message: h + " already holds the chief role",
		Hint:    fmt.Sprintf(`reach it with: op send chief "…"; to replace it: op stop %s`, h),
	}
}

// reservedName is nil unless name is ChiefAlias and role is not SessionRoleChief.
func reservedName(name, role string) *protocol.Error {
	if name != ChiefAlias || role == SessionRoleChief {
		return nil
	}
	return &protocol.Error{
		Code:    protocol.CodeBadParams,
		Message: fmt.Sprintf("the session name %q is reserved", ChiefAlias),
		Hint:    "chief names the chief of staff; start it with: op start chief, or with --role chief, or pick another --name",
	}
}
