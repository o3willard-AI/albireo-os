// Selection and comparison: the part the configurator calls when the person
// asks for advice.
//
// The product rule this encodes (product-specification §"Installation and
// hardware"): "the installer assumes people know which model they want, and
// offers advice only when asked". So nothing here runs on its own — a caller
// has to build a Request, and the Request says what the person asked for.

package modeladvice

import (
	"errors"
	"fmt"
	"sort"
	"strings"
)

// KindOf is what the person asked to compare.
type KindOf string

const (
	KindAny       KindOf = "any"
	KindLocalOnly KindOf = "local"
	KindCloudOnly KindOf = "cloud"
)

// Requirement is how strictly candidates must have been verified. Measured is
// the honest default for this release: every candidate has been measured on
// Albireo's own corpora, but the five-check gate has not been run against any
// of them yet, so requiring Verified yields nothing and says so. When the
// verification runner (milestone-5 T5) lands, the installer switches the
// default to Verified and the list gains verified entries.
type Requirement string

const (
	RequireMeasured Requirement = "measured"
	RequireVerified Requirement = "verified"
)

// DefaultWant is how many candidates the product asks for ("compare three top
// candidates"). Fewer than this is reported as a gap, never padded out.
const DefaultWant = 3

// Request is one explicit request for advice.
type Request struct {
	Kind      KindOf
	MemoryMiB int // 0 means unknown: then no candidate is excluded for memory
	Require   Requirement
	Want      int
}

// exclusion is one reason a model was left out of a comparison. The reason is
// short ("a local model"), the detail says what the model actually is, so the
// gap sentence reads like an explanation rather than a status code.
type exclusion struct {
	reason string
	detail string
}

// ErrNoCandidates is returned when nothing in the list can be compared. The
// Comparison is still returned so the caller can show why.
var ErrNoCandidates = errors.New("no candidate in this release's advice list can be compared")

// Comparison is the answer: who was compared, on what, who leads where, and
// what the release cannot currently back. It is JSON-ready because the
// configurator renders it in the first-boot web UI.
type Comparison struct {
	ListVersion string      `json:"list_version"`
	Released    string      `json:"released"`
	Request     RequestView `json:"request"`
	Candidates  []Candidate `json:"candidates"`
	Rows        []Row       `json:"rows"`
	Gaps        []string    `json:"gaps,omitempty"`
	Caveats     []string    `json:"caveats,omitempty"`
}

// RequestView is the Request as the operator stated it, echoed for the screen.
type RequestView struct {
	Kind      string `json:"kind"`
	MemoryMiB int    `json:"memory_mib,omitempty"`
	Require   string `json:"require"`
	Want      int    `json:"want"`
}

// Candidate is one compared model.
type Candidate struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	Kind             string `json:"kind"`
	Provider         string `json:"provider"`
	Rank             int    `json:"rank"`
	Verification     string `json:"verification"`
	VerificationNote string `json:"verification_note"`
	Cells            []Cell `json:"cells"`
}

// Cell is one candidate's value in one dimension. Value is nil when the release
// has no score for it, which renders as an em dash — an unknown score is never
// shown or ranked as a low one.
type Cell struct {
	Dimension string `json:"dimension"`
	Value     *int   `json:"value,omitempty"`
	Display   string `json:"display"`
	Basis     string `json:"basis"`
	Winner    bool   `json:"winner"`
}

// Row is one dimension of the comparison, with its meaning from the spec.
type Row struct {
	Dimension string   `json:"dimension"`
	Meaning   string   `json:"meaning"`
	Winners   []string `json:"winners,omitempty"`
	Tie       bool     `json:"tie,omitempty"`
}

// dimensionOrder fixes the presentation order, so output never depends on map
// iteration. It is also the order of every Cell slice.
var dimensionOrder = []string{"quality", "speed", "price", "privacy"}

// Compare selects the candidates for a Request and compares them.
//
// The selection is a stated policy, not a heuristic: rank by verification
// status first (verified before measured), then by quality, speed, privacy and
// price with missing values last, and finally by id. That is a total order, so
// the same list always yields the same comparison.
func Compare(l *List, req Request) (*Comparison, error) {
	if err := req.normalise(); err != nil {
		return nil, err
	}
	cmp := &Comparison{
		ListVersion: l.ListVersion,
		Released:    l.Released,
		Request:     RequestView{Kind: string(req.Kind), MemoryMiB: req.MemoryMiB, Require: string(req.Require), Want: req.Want},
	}

	var eligible []Model
	excluded := map[exclusion][]string{}
	for _, m := range l.Models {
		switch {
		case m.Verification.Status == StatusWithdrawn:
			excluded[exclusion{"verified", "it is marked withdrawn in this list"}] = append(excluded[exclusion{"verified", "it is marked withdrawn in this list"}], m.Name)
			continue
		case !req.Require.permits(m.Verification.Status):
			excluded[exclusion{
				reason: string(req.Require) + " run",
				detail: fmt.Sprintf("its verification status is %q, and this comparison asked for a %s model", m.Verification.Status, req.Require),
			}] = append(excluded[exclusion{
				reason: string(req.Require) + " run",
				detail: fmt.Sprintf("its verification status is %q, and this comparison asked for a %s model", m.Verification.Status, req.Require),
			}], m.Name)
			continue
		case !req.Kind.wants(m.Kind):
			excluded[exclusion{"a " + string(req.Kind) + " model", "it is a " + m.Kind + " model"}] =
				append(excluded[exclusion{"a " + string(req.Kind) + " model", "it is a " + m.Kind + " model"}], m.Name)
			continue
		case m.Kind == KindLocal && req.MemoryMiB > 0 && m.MinMemoryMiB > req.MemoryMiB:
			e := exclusion{"enough memory", fmt.Sprintf("it needs %d MiB and this machine has %d MiB", m.MinMemoryMiB, req.MemoryMiB)}
			excluded[e] = append(excluded[e], m.Name)
			continue
		}
		eligible = append(eligible, m)
	}

	sort.SliceStable(eligible, func(i, j int) bool { return less(eligible[i], eligible[j]) })
	if len(eligible) > req.Want {
		eligible = eligible[:req.Want]
	}

	for i, m := range eligible {
		cmp.Candidates = append(cmp.Candidates, newCandidate(i+1, m))
	}
	cmp.Rows = rows(l, cmp.Candidates)
	cmp.Gaps = gaps(l, req, eligible, excluded)
	cmp.Caveats = caveats(l, req, cmp.Candidates)
	if len(cmp.Candidates) == 0 {
		return cmp, ErrNoCandidates
	}
	return cmp, nil
}

func (r *Request) normalise() error {
	if r.Kind == "" {
		r.Kind = KindAny
	}
	switch r.Kind {
	case KindAny, KindLocalOnly, KindCloudOnly:
	default:
		return fmt.Errorf("kind %q is not %q, %q or %q", r.Kind, KindAny, KindLocalOnly, KindCloudOnly)
	}
	if r.Require == "" {
		r.Require = RequireMeasured
	}
	switch r.Require {
	case RequireMeasured, RequireVerified:
	default:
		return fmt.Errorf("require %q is not %q or %q", r.Require, RequireMeasured, RequireVerified)
	}
	if r.Want == 0 {
		r.Want = DefaultWant
	}
	if r.Want < 1 {
		return fmt.Errorf("want %d: a comparison needs at least one candidate", r.Want)
	}
	return nil
}

func (k KindOf) wants(kind string) bool {
	switch k {
	case KindLocalOnly:
		return kind == KindLocal
	case KindCloudOnly:
		return kind == KindCloud
	}
	return true
}

func (r Requirement) permits(status string) bool {
	switch r {
	case RequireVerified:
		return status == StatusVerified
	}
	return status == StatusVerified || status == StatusMeasured
}

func statusRank(status string) int {
	switch status {
	case StatusVerified:
		return 2
	case StatusMeasured:
		return 1
	}
	return 0
}

// less is the release's ranking, dimension by dimension, ending in the id so
// that the order is total and the output is reproducible.
func less(a, b Model) bool {
	if ra, rb := statusRank(a.Verification.Status), statusRank(b.Verification.Status); ra != rb {
		return ra > rb
	}
	for _, dim := range dimensionOrder {
		av, aok := a.Scores.Map()[dim].Number()
		bv, bok := b.Scores.Map()[dim].Number()
		if aok != bok {
			return aok // a score beats no score
		}
		if aok && av != bv {
			return av > bv // higher is better on every dimension (price = cheaper)
		}
	}
	return a.ID < b.ID
}

func newCandidate(rank int, m Model) Candidate {
	c := Candidate{
		ID:               m.ID,
		Name:             m.Name,
		Kind:             m.Kind,
		Provider:         m.Provider,
		Rank:             rank,
		Verification:     m.Verification.Status,
		VerificationNote: verificationNote(m),
	}
	for _, dim := range dimensionOrder {
		s := m.Scores.Map()[dim]
		cell := Cell{Dimension: dim, Basis: s.Basis, Display: "—"}
		if v, ok := s.Number(); ok {
			cell.Value = &v
			cell.Display = fmt.Sprintf("%d", v)
		}
		c.Cells = append(c.Cells, cell)
	}
	return c
}

// verificationNote is the sentence the configurator shows, in plain words, so
// the screen never implies more verification than the release has done.
func verificationNote(m Model) string {
	switch m.Verification.Status {
	case StatusVerified:
		return fmt.Sprintf("passed the full verification gate (checked %s)", m.Verification.Checked)
	case StatusMeasured:
		parts := make([]string, 0, len(m.Verification.Runs))
		for _, r := range m.Verification.Runs {
			parts = append(parts, fmt.Sprintf("%s: %s at %d ms mean", r.Role, counts(r.Counts), r.MeanMillis))
		}
		return fmt.Sprintf("measured on Albireo's own corpora (%s), full gate not run yet — candidate, not verified", strings.Join(parts, "; "))
	case StatusWithdrawn:
		return "withdrawn from this list"
	}
	return "not measured and not verified by this release"
}

func counts(c map[string]int) string {
	keys := make([]string, 0, len(c))
	for k := range c {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		parts = append(parts, fmt.Sprintf("%s %d", strings.ReplaceAll(k, "_", " "), c[k]))
	}
	return strings.Join(parts, ", ")
}

// rows builds the per-dimension rows and marks the leader in each. A dimension
// where fewer than two candidates have a value has no winner: there is nothing
// to lead.
func rows(l *List, cands []Candidate) []Row {
	var out []Row
	for _, dim := range dimensionOrder {
		row := Row{Dimension: dim, Meaning: l.Scores.Dimensions.Map()[dim]}
		best, ok := -1, false
		known := 0
		for _, c := range cands {
			for _, cell := range c.Cells {
				if cell.Dimension != dim || cell.Value == nil {
					continue
				}
				known++
				if !ok || *cell.Value > best {
					best, ok = *cell.Value, true
				}
			}
		}
		if known < 2 {
			out = append(out, row)
			continue
		}
		for i := range cands {
			for j := range cands[i].Cells {
				if cands[i].Cells[j].Dimension == dim && cands[i].Cells[j].Value != nil && *cands[i].Cells[j].Value == best {
					cands[i].Cells[j].Winner = true
					row.Winners = append(row.Winners, cands[i].ID)
				}
			}
		}
		row.Tie = len(row.Winners) > 1
		out = append(out, row)
	}
	return out
}

// gaps explains what the release could not offer. The product spec requires an
// explanation when the advice step fails, so gaps are sentences, not codes.
func gaps(l *List, req Request, eligible []Model, excluded map[exclusion][]string) []string {
	var out []string
	if len(eligible) < req.Want {
		out = append(out, fmt.Sprintf("asked for %d candidates, this release's list offers %d after filtering", req.Want, len(eligible)))
	}
	keys := make([]exclusion, 0, len(excluded))
	for e := range excluded {
		keys = append(keys, e)
	}
	sort.Slice(keys, func(i, j int) bool {
		if keys[i].reason != keys[j].reason {
			return keys[i].reason < keys[j].reason
		}
		return keys[i].detail < keys[j].detail
	})
	for _, e := range keys {
		names := excluded[e]
		sort.Strings(names)
		out = append(out, fmt.Sprintf("left out for want of %s: %s (%s)", e.reason, strings.Join(names, ", "), e.detail))
	}
	if req.Kind != KindLocalOnly {
		var cloud []string
		for _, m := range l.Models {
			if m.Kind == KindCloud {
				cloud = append(cloud, fmt.Sprintf("%s is %q", m.Name, m.Verification.Status))
			}
		}
		if len(cloud) > 0 && !hasKind(eligible, KindCloud) {
			out = append(out, "no cloud candidate can be recommended yet: "+strings.Join(cloud, ", ")+
				" — the cloud entries ship with quoted prices only, pending the model-verification work")
		}
	}
	return out
}

func hasKind(models []Model, kind string) bool {
	for _, m := range models {
		if m.Kind == kind {
			return true
		}
	}
	return false
}

// caveats are generated from the data on screen, so a comparison can never
// present a measured number or an editorial judgement without saying which it
// is. A caveat is emitted only when it applies to a candidate actually shown.
func caveats(l *List, req Request, cands []Candidate) []string {
	var out []string
	out = append(out, fmt.Sprintf("advice list %s, dated %s: these scores are that release's judgement, not a live measurement",
		l.ListVersion, l.Released))

	byDimBasis := map[string]map[string][]string{}
	for _, c := range cands {
		for _, cell := range c.Cells {
			if byDimBasis[cell.Dimension] == nil {
				byDimBasis[cell.Dimension] = map[string][]string{}
			}
			byDimBasis[cell.Dimension][cell.Basis] = append(byDimBasis[cell.Dimension][cell.Basis], c.Name)
		}
	}
	for _, dim := range dimensionOrder {
		bases := byDimBasis[dim]
		for _, basis := range []string{BasisMeasured, BasisQuoted, BasisEditorial, BasisUnknown} {
			names := bases[basis]
			if len(names) == 0 {
				continue
			}
			sort.Strings(names)
			switch basis {
			case BasisMeasured:
				out = append(out, fmt.Sprintf("%s: measured on Albireo's own machine for %s — your hardware will differ", dim, strings.Join(names, ", ")))
			case BasisQuoted:
				out = append(out, fmt.Sprintf("%s: a provider's quote for %s, not a measurement — a quote changes without this list changing", dim, strings.Join(names, ", ")))
			case BasisEditorial:
				out = append(out, fmt.Sprintf("%s: the release's judgement for %s, not a measurement", dim, strings.Join(names, ", ")))
			case BasisUnknown:
				out = append(out, fmt.Sprintf("%s: this release has no score for %s (shown as —, and it is never ranked as if it were the lowest)", dim, strings.Join(names, ", ")))
			}
		}
	}

	var unverified []string
	for _, c := range cands {
		if c.Verification != StatusVerified {
			unverified = append(unverified, c.Name)
		}
	}
	if len(unverified) > 0 {
		out = append(out, "no model in this comparison has passed the full verification gate yet ("+
			strings.Join(unverified, ", ")+") — the installer's gate decides before any of them is used")
	}
	// Whether the list contains a gate-verified model at all is a property of the
	// list, not of this comparison: say it even when nothing was compared, so an
	// empty screen explains itself.
	if verified := countStatus(l, StatusVerified); verified == 0 {
		out = append(out, "this release's list has no model that has passed the full verification gate yet (milestone-5 T5)")
		if req.Require == RequireMeasured {
			out = append(out, "strict mode (require=verified) is off: with no gate-verified model in the list that comparison would be empty")
		}
	}
	return out
}

func countStatus(l *List, status string) int {
	n := 0
	for _, m := range l.Models {
		if m.Verification.Status == status {
			n++
		}
	}
	return n
}

// Map exposes the dimension meanings under their spec names.
func (d Dimensions) Map() map[string]string {
	return map[string]string{
		"quality": d.Quality.Meaning,
		"speed":   d.Speed.Meaning,
		"price":   d.Price.Meaning,
		"privacy": d.Privacy.Meaning,
	}
}
