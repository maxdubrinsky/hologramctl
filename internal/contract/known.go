package contract

import "strings"

// Deviation is a confirmed, documented way the live API departs from its
// spec. Listing it keeps the daily check quiet about something already known,
// so a failure always means something new. Each entry says what was observed
// and when, and should be deleted once Hologram fixes the spec or the API;
// a deviation that stops occurring is reported so the list cannot rot.
type Deviation struct {
	Operation string
	// Contains matches a substring of the problem text.
	Contains string
	Note     string
}

// Known lists deviations confirmed against the live API.
var Known = []Deviation{
	{
		Operation: "getCurrentUser",
		Contains:  `/data/registered: string doesn't match the format "date-time"`,
		Note:      "Observed 2026-12-01: registered is \"YYYY-MM-DD HH:MM:SS\" (UTC, no T or zone), but the spec documents RFC 3339 date-time.",
	},
}

// classify splits a probe's problems into new ones and known deviations, and
// returns the known deviations for this operation that did not occur.
func classify(r Result) (fresh, known []string) {
	for _, p := range r.Problems {
		matched := false
		for _, d := range Known {
			if d.Operation == r.Operation && strings.Contains(p, d.Contains) {
				known = append(known, p+" (known: "+d.Note+")")
				matched = true
				break
			}
		}
		if !matched {
			fresh = append(fresh, p)
		}
	}
	return fresh, known
}

// Unseen returns known deviations whose operation ran cleanly, which means
// the entry may be stale.
func Unseen(results []Result) []Deviation {
	ranClean := map[string]bool{}
	seen := map[string]bool{}
	for _, r := range results {
		if r.Skipped != "" {
			continue
		}
		_, known := classify(r)
		for _, d := range Known {
			if d.Operation != r.Operation {
				continue
			}
			for _, k := range known {
				if strings.Contains(k, d.Contains) {
					seen[d.Operation+d.Contains] = true
				}
			}
		}
		ranClean[r.Operation] = true
	}
	var out []Deviation
	for _, d := range Known {
		if ranClean[d.Operation] && !seen[d.Operation+d.Contains] {
			out = append(out, d)
		}
	}
	return out
}

// New reports the problems in r that are not known deviations.
func (r Result) New() []string {
	fresh, _ := classify(r)
	return fresh
}

// KnownProblems reports the problems in r that are known deviations.
func (r Result) KnownProblems() []string {
	_, known := classify(r)
	return known
}
