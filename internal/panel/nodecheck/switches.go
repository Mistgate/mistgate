//go:build !js

package nodecheck

import (
	"context"

	"github.com/mistgate/mistgate/internal/node/nodecheck"
)

// The switches of the external sources of the node checks: the owner turns each service a node calls on or off. They are settings, one
// key to a source ("1" on, "0" off), so that two switches made at once never undo each other (SetSettingIfChanged is one statement).
// A key that is missing, or holds anything else, is the source's default: on, unless the source is opt-in. The panel decides what the
// node asks; the agent only does what the command says (and an empty list is never sent).
//
// Two kinds of source stop the whole check when none is left:
//   - the canary of the IP region check (cloudflare): the node asks it whatever the list says, and an old agent asks it even when it
//     is not in the list, so a switched-off canary is the check switched off;
//   - the controls of the site check: they are what tells a site that is shut from a node that has no network, so a command without
//     one is not sent (and the agent would refuse it).
const (
	settingSourcePrefix = "nodecheck.source."
	settingSitePrefix   = "nodecheck.site."

	// reasonDisabled is why a source was not asked: the owner switched it off. It is the panel's own word: it is not in the agent's
	// vocabulary (reasons), so an agent cannot send it, and the panel never counts it as an answer or as a failure.
	reasonDisabled = "disabled"
	// verdictDisabled is the same for a site.
	verdictDisabled = "disabled"

	// errSourcesOff is the answer of the button when every source of the check is switched off, and the state of the check then.
	errSourcesOff = "sources_off"

	// siteGroupControl is the group the switches list the controls of the site check in; no site of the list has it.
	siteGroupControl = "controls"
)

// switchItem is one thing the owner can switch.
type switchItem struct {
	check  string // ip_region | site_reach
	id     string
	group  string
	host   string
	optIn  bool
	v6     bool
	plain  bool
	canary bool
	// control is a control of the site check.
	control bool
}

func (it switchItem) key() string {
	if it.check == kindSiteReach {
		return settingSitePrefix + it.id
	}
	return settingSourcePrefix + it.id
}

// off says the item is switched off by the settings kv holds (the values of every key, missing ones absent).
func (it switchItem) off(kv map[string]string) bool {
	switch kv[it.key()] {
	case "1":
		return false
	case "0":
		return true
	}
	return it.optIn
}

// switchItems are all the switches, in the order they are shown: the sources of the IP region check as the agent lists them, then the
// sites of the site check, then its controls.
func switchItems() []switchItem {
	var out []switchItem
	for _, in := range nodecheck.Sources() {
		out = append(out, switchItem{check: kindIPRegion, id: in.ID, group: in.Group, host: in.Host, optIn: in.OptIn, v6: in.V6, plain: in.Plain, canary: in.ID == nodecheck.Canary})
	}
	for _, control := range []bool{false, true} {
		for _, d := range siteList {
			if d.Control != control {
				continue
			}
			group := d.Group
			if control {
				group = siteGroupControl
			}
			out = append(out, switchItem{check: kindSiteReach, id: d.ID, group: group, host: d.Host, v6: true, control: control})
		}
	}
	return out
}

func findSwitch(check, id string) (switchItem, bool) {
	for _, it := range switchItems() {
		if it.check == check && it.id == id {
			return it, true
		}
	}
	return switchItem{}, false
}

// switchKeys are the setting keys of every switch.
func switchKeys() []string {
	items := switchItems()
	keys := make([]string, len(items))
	for i, it := range items {
		keys[i] = it.key()
	}
	return keys
}

// switchValues reads the settings of every switch at once, so that one run (or one answer) sees one state of them. An error is not
// "everything is on": the caller must not ask anything on a state it could not read.
func (s *Service) switchValues(ctx context.Context) (map[string]string, error) {
	return s.st.SettingValues(ctx, switchKeys())
}

// offSet is the ids of a check that are switched off.
func offSet(check string, kv map[string]string) map[string]bool {
	off := map[string]bool{}
	for _, it := range switchItems() {
		if it.check == check && it.off(kv) {
			off[it.id] = true
		}
	}
	return off
}

// overlay puts the switches as they are now on a stored record, so that a switch shows at once and not after the next run: a source
// that is off now is "disabled" with no country (and so out of the consensus and of k of n), and a "disabled" entry of a source that
// is on again is left out until a run asks it.
func (r record) overlay(off map[string]bool) record {
	var srcs []srcRec
	for _, e := range r.Sources {
		switch {
		case off[e.ID]:
			if e.Group == nodecheck.GeoDB && e.Reason == nodecheck.ReasonOK && e.Country != "" {
				r.silenced = true // it had voted, and its vote is taken away
			}
			e.Reason, e.Country, e.MS = reasonDisabled, "", 0
		case e.Reason == reasonDisabled:
			continue
		}
		srcs = append(srcs, e)
	}
	var flags []flagRec
	for _, f := range r.Flags {
		switch {
		case off[f.ID]:
			f.Reason, f.Value = reasonDisabled, ""
		case f.Reason == reasonDisabled:
			continue
		}
		flags = append(flags, f)
	}
	r.Sources, r.Flags = srcs, flags
	// what a source that is off said of the address (its type, "anonymizer") goes with it
	if r.AnonFrom != "" && off[r.AnonFrom] {
		r.Anon, r.AnonFrom = "", ""
	}
	if r.TypeFrom != "" && off[r.TypeFrom] {
		r.IPType, r.TypeFrom = "", ""
	}
	return r
}

// overlay is the same for a site record.
func (r siteRecord) overlay(off map[string]bool) siteRecord {
	var sites []siteRec
	for _, e := range r.Sites {
		switch {
		case off[e.ID]:
			e.Verdict, e.Layer, e.HTTP, e.MS = verdictDisabled, "", 0, 0
		case e.Verdict == verdictDisabled:
			continue
		}
		sites = append(sites, e)
	}
	r.Sites = sites
	return r
}

// checkOff says a check has nothing left to ask. For the IP region check that is the canary off, or every source off; for the site
// check no control left, or no site left.
func checkOff(check string, off map[string]bool) bool {
	var on, onControl int
	for _, it := range switchItems() {
		if it.check != check || off[it.id] {
			continue
		}
		if it.control {
			onControl++
		} else {
			on++
		}
	}
	if check == kindSiteReach {
		return onControl == 0 || on == 0
	}
	return off[nodecheck.Canary] || on == 0
}
