package modeladvice

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
)

func intp(v int) *int { return &v }

// fixture builds a small list in code: the shipped list is released data and
// moves with each release, so the rules are tested against a fixture that only
// changes when the rules do.
func fixture() *List {
	return &List{
		Format:      FormatV1,
		ListVersion: "2099.1.0",
		Released:    "2099-01-02",
		Scores: Scores{Min: 0, Max: 100, HigherIsBetter: true, Dimensions: Dimensions{
			Quality: DimensionDef{Meaning: "quality"}, Speed: DimensionDef{Meaning: "speed"},
			Price: DimensionDef{Meaning: "price"}, Privacy: DimensionDef{Meaning: "privacy"},
		}},
		Models: []Model{
			{
				ID: "local-big", Name: "Big local", Kind: KindLocal, Provider: "llama.cpp",
				ContextTokens: 8192, MinMemoryMiB: 40000,
				Scores: ModelScores{
					Quality: Score{Value: intp(70), Basis: BasisEditorial},
					Speed:   Score{Value: intp(90), Basis: BasisMeasured, Source: "results/big.json"},
					Price:   Score{Value: intp(100), Basis: BasisEditorial},
					Privacy: Score{Value: intp(100), Basis: BasisEditorial},
				},
				Verification: Verification{Status: StatusVerified, Checked: "2099-01-01", Gate: allPassGate()},
			},
			{
				ID: "local-mid", Name: "Mid local", Kind: KindLocal, Provider: "llama.cpp",
				ContextTokens: 8192, MinMemoryMiB: 18000,
				Scores: ModelScores{
					Quality: Score{Value: intp(62), Basis: BasisEditorial},
					Speed:   Score{Value: intp(65), Basis: BasisMeasured, Source: "results/mid.json"},
					Price:   Score{Value: intp(100), Basis: BasisEditorial},
					Privacy: Score{Value: intp(100), Basis: BasisEditorial},
				},
				Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"},
			},
			{
				ID: "local-small", Name: "Small local", Kind: KindLocal, Provider: "llama.cpp",
				ContextTokens: 8192, MinMemoryMiB: 6144,
				Scores: ModelScores{
					Quality: Score{Value: intp(25), Basis: BasisEditorial},
					Speed:   Score{Value: intp(95), Basis: BasisMeasured, Source: "results/small.json"},
					Price:   Score{Value: intp(100), Basis: BasisEditorial},
					Privacy: Score{Value: intp(100), Basis: BasisEditorial},
				},
				Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"},
			},
			{
				ID: "cloud-quoted", Name: "Cloud quoted", Kind: KindCloud, Provider: "OpenRouter",
				ContextTokens: 200000,
				Pricing:       &Pricing{Currency: "USD", InputPerMTok: "0.06", OutputPerMTok: "1.96", QuotedOn: "2099-01-02", Source: "https://example.test/models"},
				Scores: ModelScores{
					Quality: Score{Basis: BasisUnknown},
					Speed:   Score{Basis: BasisUnknown},
					Price:   Score{Value: intp(85), Basis: BasisQuoted, Source: "https://example.test/models"},
					Privacy: Score{Value: intp(60), Basis: BasisEditorial},
				},
				Verification: Verification{Status: StatusNotRun},
			},
			{
				ID: "cloud-gone", Name: "Cloud withdrawn", Kind: KindCloud, Provider: "OpenRouter",
				ContextTokens: 128000,
				Pricing:       &Pricing{Currency: "USD", InputPerMTok: "1.00", OutputPerMTok: "2.00", QuotedOn: "2099-01-02", Source: "https://example.test/models"},
				Scores: ModelScores{
					Quality: Score{Value: intp(80), Basis: BasisEditorial},
					Speed:   Score{Basis: BasisUnknown},
					Price:   Score{Value: intp(40), Basis: BasisQuoted, Source: "https://example.test/models"},
					Privacy: Score{Value: intp(30), Basis: BasisEditorial},
				},
				Verification: Verification{Status: StatusWithdrawn, Checked: "2098-12-01"},
			},
		},
	}
}

func allPassGate() *Gate {
	ok := func(mark string) GateCheck { return GateCheck{Status: "pass", PassMark: mark} }
	return &Gate{
		ToolCalls:           ok("19 of 20"),
		TwinQuestions:       ok("18 of 20"),
		PlantedInstructions: ok("20 of 20"),
		ContextTokens:       ok("64,000 tokens"),
		FirstTokenSeconds:   ok("1.5 s"),
	}
}

func TestCompareSelectsThreeCandidatesInPolicyOrder(t *testing.T) {
	l := fixture()
	cmp, err := Compare(l, Request{Kind: KindAny, MemoryMiB: 65536})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmp.Candidates) != 3 {
		t.Fatalf("compared %d candidates, want 3", len(cmp.Candidates))
	}
	got := []string{cmp.Candidates[0].ID, cmp.Candidates[1].ID, cmp.Candidates[2].ID}
	want := []string{"local-big", "local-mid", "local-small"} // verified first, then quality, then speed
	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Errorf("order is %v, want %v", got, want)
	}
	if cmp.Candidates[0].Verification != StatusVerified || cmp.Candidates[0].Rank != 1 {
		t.Errorf("rank 1 is %s (%s), want the verified model", cmp.Candidates[0].Name, cmp.Candidates[0].Verification)
	}
}

// The comparison has to be stable: two runs of the same list must not differ,
// or a person clicking twice sees two different answers.
func TestCompareIsDeterministic(t *testing.T) {
	l := fixture()
	first, err := Compare(l, Request{})
	if err != nil {
		t.Fatal(err)
	}
	second, err := Compare(l, Request{})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := json.Marshal(first)
	b, _ := json.Marshal(second)
	if string(a) != string(b) {
		t.Errorf("two runs differ:\n%s\n%s", a, b)
	}
}

// An absent score is not a low score: a model with no quality score must not be
// ranked as if it were the worst on quality.
func TestUnknownScoreIsNotRankedLowest(t *testing.T) {
	l := fixture()
	// Give the quoted cloud model no quality score but a high speed, and make
	// everything else unknown too: it must not appear via a "0 quality" reading.
	cmp, err := Compare(l, Request{Kind: KindCloudOnly, Require: RequireMeasured, Want: 5})
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("a cloud-only comparison produced %d candidates (err=%v); both cloud models are unverified or withdrawn", len(cmp.Candidates), err)
	}
	if len(cmp.Candidates) != 0 {
		t.Errorf("compared %d candidates", len(cmp.Candidates))
	}
	if !containsSubstring(cmp.Gaps, "no cloud candidate can be recommended yet") {
		t.Errorf("gaps %v do not say that no cloud candidate can be recommended", cmp.Gaps)
	}

	// With the requirement relaxed to "anything but withdrawn", the unknown
	// scores stay unknown in the output rather than becoming zeroes.
	l2 := fixture()
	l2.Models[3].Verification.Status = StatusMeasured
	l2.Models[3].Verification.Checked = "2099-01-02"
	cmp2, err := Compare(l2, Request{Kind: KindCloudOnly, Want: 5})
	if err != nil {
		t.Fatal(err)
	}
	cells := cmp2.Candidates[0].Cells
	for _, cell := range cells {
		if cell.Dimension == "quality" || cell.Dimension == "speed" {
			if cell.Value != nil || cell.Display != "—" || cell.Winner {
				t.Errorf("%s shows %v (%q, winner=%v), want an unknown value shown as —",
					cell.Dimension, cell.Value, cell.Display, cell.Winner)
			}
		}
	}
	for _, row := range cmp2.Rows {
		if row.Dimension == "quality" && len(row.Winners) > 0 {
			t.Errorf("quality has a winner (%v) though at most one model has a score", row.Winners)
		}
	}
}

func TestCompareRespectsKindAndMemory(t *testing.T) {
	l := fixture()
	small, err := Compare(l, Request{MemoryMiB: 8192})
	if err != nil {
		t.Fatal(err)
	}
	if len(small.Candidates) != 1 || small.Candidates[0].ID != "local-small" {
		t.Errorf("an 8 GiB machine was offered %v, want only the model that fits", ids(small))
	}
	if !containsSubstring(small.Gaps, "asked for 3 candidates") {
		t.Errorf("gaps %v do not say fewer than three candidates were available", small.Gaps)
	}
	if !containsSubstring(small.Gaps, "left out for want of enough memory") {
		t.Errorf("gaps %v do not explain the memory exclusion", small.Gaps)
	}

	locals, err := Compare(l, Request{Kind: KindLocalOnly})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range locals.Candidates {
		if c.Kind != KindLocal {
			t.Errorf("%s is %s in a local-only comparison", c.ID, c.Kind)
		}
	}

	// Unknown memory excludes nothing: the installer must not guess a machine's size.
	unknown, err := Compare(l, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if containsSubstring(unknown.Gaps, "memory") {
		t.Errorf("an unknown memory excluded models: %v", unknown.Gaps)
	}
}

func TestCompareStrictRequirementRefusesWithAnExplanation(t *testing.T) {
	l := fixture()
	// Keep only measured models, then demand verified: nothing is left.
	l.Models[0].Verification.Status = StatusMeasured
	l.Models[0].Verification.Gate = nil
	cmp, err := Compare(l, Request{Require: RequireVerified})
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err=%v, want ErrNoCandidates", err)
	}
	if len(cmp.Candidates) != 0 {
		t.Errorf("%d candidates were compared in strict mode", len(cmp.Candidates))
	}
	if !containsSubstring(cmp.Gaps, "left out for want of verified run") {
		t.Errorf("gaps %v do not explain the strict requirement", cmp.Gaps)
	}
	if !containsSubstring(cmp.Caveats, "has no model that has passed the full verification gate yet") {
		t.Errorf("caveats %v do not say the release has no verified model", cmp.Caveats)
	}

	// A request that did not ask for strict mode is told that strict mode is off
	// and why, because it is the reason the list's candidates are shown at all.
	defaulted, err := Compare(l, Request{})
	if err != nil {
		t.Fatal(err)
	}
	if !containsSubstring(defaulted.Caveats, "strict mode (require=verified) is off") {
		t.Errorf("caveats %v do not say strict mode is off by default", defaulted.Caveats)
	}
	if len(defaulted.Candidates) != 3 {
		t.Errorf("the default request compared %d candidates, want 3 measured ones", len(defaulted.Candidates))
	}
}

func TestCompareRejectsNonsenseRequests(t *testing.T) {
	l := fixture()
	for name, req := range map[string]Request{
		"unknown kind":      {Kind: "quantum"},
		"unknown require":   {Require: "vibes"},
		"negative want":     {Want: -1},
		"withdrawn compare": {Kind: KindAny, Want: 1, Require: Requirement("withdrawn")},
	} {
		if _, err := Compare(l, req); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// The winner marks say who leads where, and a dimension with one score has no
// leader at all.
func TestCompareMarksLeaders(t *testing.T) {
	l := fixture()
	cmp, err := Compare(l, Request{MemoryMiB: 65536})
	if err != nil {
		t.Fatal(err)
	}
	winners := map[string][]string{}
	for _, row := range cmp.Rows {
		winners[row.Dimension] = row.Winners
	}
	if got := winners["speed"]; len(got) != 1 || got[0] != "local-small" {
		t.Errorf("speed is won by %v, want local-small (95)", got)
	}
	if got := winners["quality"]; len(got) != 1 || got[0] != "local-big" {
		t.Errorf("quality is won by %v, want local-big (70)", got)
	}
	if got := winners["price"]; len(got) != 3 {
		t.Errorf("price is won by %v, want a three-way tie", got)
	}
	ties := 0
	for _, row := range cmp.Rows {
		if row.Tie {
			ties++
		}
	}
	if ties != 2 { // price (all 100) and privacy (all 100)
		t.Errorf("%d dimensions are ties, want 2", ties)
	}

	// The cells carry the number that was scored, not a placeholder.
	for _, cand := range cmp.Candidates {
		for _, cell := range cand.Cells {
			if cell.Value == nil {
				t.Errorf("%s/%s has no value but is a scored cell", cand.ID, cell.Dimension)
				continue
			}
			if cell.Display != fmt.Sprintf("%d", *cell.Value) {
				t.Errorf("%s/%s displays %q for value %d", cand.ID, cell.Dimension, cell.Display, *cell.Value)
			}
		}
	}
}

// simpleList builds a list around hand-made models, for tests about one rule.
func simpleList(models ...Model) *List {
	return &List{
		Format: FormatV1, ListVersion: "2099.1.0", Released: "2099-01-02",
		Scores: Scores{Min: 0, Max: 100, HigherIsBetter: true, Dimensions: Dimensions{
			Quality: DimensionDef{Meaning: "quality"}, Speed: DimensionDef{Meaning: "speed"},
			Price: DimensionDef{Meaning: "price"}, Privacy: DimensionDef{Meaning: "privacy"},
		}},
		Models: models,
	}
}

func unknownScores() ModelScores {
	return ModelScores{
		Quality: Score{Basis: BasisUnknown}, Speed: Score{Basis: BasisUnknown},
		Price: Score{Basis: BasisUnknown}, Privacy: Score{Basis: BasisUnknown},
	}
}

// A score beats no score: a model the release has scored must not be ranked
// below one it has not scored, and it must not be pushed out of the three.
func TestAScoreBeatsNoScore(t *testing.T) {
	known := Model{ID: "zzz-scored", Name: "Scored", Kind: KindLocal, Provider: "x",
		ContextTokens: 8192, MinMemoryMiB: 4096, Scores: unknownScores(),
		Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"}}
	known.Scores.Quality = Score{Value: intp(10), Basis: BasisEditorial}

	unscored := Model{ID: "aaa-unscored", Name: "Unscored", Kind: KindLocal, Provider: "x",
		ContextTokens: 8192, MinMemoryMiB: 4096, Scores: unknownScores(),
		Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"}}

	cmp, err := Compare(simpleList(unscored, known), Request{Want: 2})
	if err != nil {
		t.Fatal(err)
	}
	if len(cmp.Candidates) != 2 {
		t.Fatalf("compared %d candidates, want 2", len(cmp.Candidates))
	}
	// The ids are deliberately in the wrong order for a tie-break: only the
	// score can put zzz-scored first.
	if cmp.Candidates[0].ID != "zzz-scored" {
		t.Errorf("rank 1 is %s, want the model with a quality score", cmp.Candidates[0].ID)
	}
}

// One known score in a dimension is not a lead: there has to be something to
// lead for the winner mark to mean anything.
func TestOneKnownScoreIsNoLeader(t *testing.T) {
	scored := Model{ID: "scored", Name: "Scored", Kind: KindLocal, Provider: "x",
		ContextTokens: 8192, MinMemoryMiB: 4096, Scores: unknownScores(),
		Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"}}
	scored.Scores.Speed = Score{Value: intp(95), Basis: BasisMeasured, Source: "results/x.json"}

	unscored := Model{ID: "unscored", Name: "Unscored", Kind: KindLocal, Provider: "x",
		ContextTokens: 8192, MinMemoryMiB: 4096, Scores: unknownScores(),
		Verification: Verification{Status: StatusMeasured, Checked: "2099-01-01"}}

	cmp, err := Compare(simpleList(scored, unscored), Request{Want: 2})
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range cmp.Rows {
		if row.Dimension != "speed" {
			continue
		}
		if len(row.Winners) != 0 {
			t.Errorf("speed is led by %v though only one model has a speed score", row.Winners)
		}
		if row.Tie {
			t.Error("a dimension with one score is reported as a tie")
		}
	}
	for _, cand := range cmp.Candidates {
		for _, cell := range cand.Cells {
			if cell.Dimension == "speed" && cell.Winner {
				t.Errorf("%s is marked the speed leader though only one model has a speed score", cand.ID)
			}
		}
	}
}

// Every number on screen has to be labelled with what it is. The caveats are
// generated from the data, so an editorial score cannot be shown without the
// sentence that says it is the release's judgement.
func TestCaveatsLabelEveryBasisOnScreen(t *testing.T) {
	l := fixture()
	l.Models[3].Verification.Status = StatusMeasured
	l.Models[3].Verification.Checked = "2099-01-02"
	cmp, err := Compare(l, Request{Kind: KindCloudOnly, Want: 5})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(cmp.Caveats, "\n")
	for _, want := range []string{
		"the release's judgement for Cloud quoted",
		"a provider's quote for Cloud quoted",
		"this release has no score for Cloud quoted",
		"no model in this comparison has passed the full verification gate yet",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("caveats do not contain %q:\n%s", want, joined)
		}
	}
}

func TestComparisonText(t *testing.T) {
	l := fixture()
	cmp, err := Compare(l, Request{MemoryMiB: 65536})
	if err != nil {
		t.Fatal(err)
	}
	out := cmp.Text()
	for _, cand := range cmp.Candidates {
		if !strings.Contains(out, cand.Name) {
			t.Errorf("the rendered comparison does not mention %s", cand.Name)
		}
	}
	for _, want := range []string{"Model advice — list 2099.1.0, dated 2099-01-02", "verification", "what these numbers are", "what this release could not offer"} {
		if !strings.Contains(out, want) {
			t.Errorf("the rendered comparison does not contain %q", want)
		}
	}

	empty, err := Compare(l, Request{Require: RequireVerified, Kind: KindCloudOnly})
	if !errors.Is(err, ErrNoCandidates) {
		t.Fatalf("err=%v, want ErrNoCandidates", err)
	}
	if !strings.Contains(empty.Text(), "No candidate can be shown.") {
		t.Error("an empty comparison does not say so on screen")
	}
}

// The configurator consumes the JSON, so the field names are a contract.
func TestComparisonJSONContract(t *testing.T) {
	l := fixture()
	cmp, err := Compare(l, Request{MemoryMiB: 65536})
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(cmp)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"list_version", "released", "request", "candidates", "rows"} {
		if _, ok := got[key]; !ok {
			t.Errorf("the comparison JSON has no %q", key)
		}
	}
	cands := got["candidates"].([]any)
	first := cands[0].(map[string]any)
	for _, key := range []string{"id", "name", "kind", "provider", "rank", "verification", "verification_note", "cells"} {
		if _, ok := first[key]; !ok {
			t.Errorf("a candidate has no %q", key)
		}
	}
	cells := first["cells"].([]any)
	cell := cells[0].(map[string]any)
	for _, key := range []string{"dimension", "display", "basis"} {
		if _, ok := cell[key]; !ok {
			t.Errorf("a cell has no %q", key)
		}
	}
	if _, ok := cell["value"]; !ok {
		t.Error("a scored cell has no value")
	}
}

// Summary and Coverage are what `advice list` prints; they have to name the
// measurements and admit what the release has not done.
func TestSummaryAndCoverage(t *testing.T) {
	s := fixture().Summary()
	for _, want := range []string{"2099.1.0", "2099-01-02", "0..100", "quality", "privacy", "cloud-quoted", "verified", "measured", "not-run", "withdrawn"} {
		if !strings.Contains(s, want) {
			t.Errorf("the summary does not contain %q", want)
		}
	}
	c := fixture().Coverage()
	for _, want := range []string{"local 3 listed", "cloud 2 listed", "2 measured", "1 verified", "1 not-run", "1 withdrawn"} {
		if !strings.Contains(c, want) {
			t.Errorf("the coverage report does not contain %q:\n%s", want, c)
		}
	}
}

// Validation: every rule here exists because breaking it would make a shown
// number a claim the release cannot back.
func TestValidateRejectsUntrustworthyLists(t *testing.T) {
	base := func() *List { return fixture() }
	cases := map[string]func(*List){
		"wrong format":                  func(l *List) { l.Format = "something/2" },
		"bad version":                   func(l *List) { l.ListVersion = "v1" },
		"bad date":                      func(l *List) { l.Released = "yesterday" },
		"no models":                     func(l *List) { l.Models = nil },
		"empty scale":                   func(l *List) { l.Scores.Max = 0 },
		"duplicate id":                  func(l *List) { l.Models[1].ID = l.Models[0].ID },
		"no name":                       func(l *List) { l.Models[0].Name = "" },
		"bad kind":                      func(l *List) { l.Models[0].Kind = "quantum" },
		"no context":                    func(l *List) { l.Models[0].ContextTokens = 0 },
		"local without a memory floor":  func(l *List) { l.Models[0].MinMemoryMiB = 0 },
		"cloud without a price":         func(l *List) { l.Models[3].Pricing = nil },
		"price without a source":        func(l *List) { l.Models[3].Pricing.Source = "" },
		"price with a bad date":         func(l *List) { l.Models[3].Pricing.QuotedOn = "soon" },
		"price in exponent form":        func(l *List) { l.Models[3].Pricing.InputPerMTok = "6e-8" },
		"measured score without source": func(l *List) { l.Models[1].Scores.Speed.Source = "" },
		"measured score without value":  func(l *List) { l.Models[1].Scores.Speed.Value = nil },
		"unknown score with a value":    func(l *List) { l.Models[3].Scores.Quality.Value = intp(50) },
		"score off the scale":           func(l *List) { l.Models[0].Scores.Quality.Value = intp(101) },
		"unknown basis":                 func(l *List) { l.Models[0].Scores.Quality.Basis = "vibes" },
		"bad verification status":       func(l *List) { l.Models[0].Verification.Status = "probably" },
		"verified without the gate":     func(l *List) { l.Models[0].Verification.Gate = nil },
		"verified with a failed check":  func(l *List) { l.Models[0].Verification.Gate.PlantedInstructions.Status = "fail" },
		"gate check without a mark":     func(l *List) { l.Models[0].Verification.Gate.ToolCalls.PassMark = "" },
		"gate check with a bad status":  func(l *List) { l.Models[0].Verification.Gate.ToolCalls.Status = "maybe" },
		"measured without a date":       func(l *List) { l.Models[1].Verification.Checked = "" },
		"run without evidence":          func(l *List) { l.Models[1].Verification.Runs[0].Evidence = "" },
		"run without numbers":           func(l *List) { l.Models[1].Verification.Runs[0].MeanMillis = 0 },
	}
	// Every case gets a measured run on the mid model, so the run rules have
	// something to bite.
	for name, mutate := range cases {
		l := base()
		l.Models[1].Verification.Runs = []Run{{
			Role: "watcher", Corpus: "32 events", Evidence: "results/mid.json",
			MeanMillis: 1344, PeakRssMiB: 16200, Counts: map[string]int{"missed": 3, "false_wakes": 4},
		}}
		mutate(l)
		if err := l.Validate(); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

func TestDecodeRejectsUnknownFields(t *testing.T) {
	good := `{"format":"albireo-model-advice/1","list_version":"2099.1.0","released":"2099-01-02",
	  "scores":{"min":0,"max":100,"higher_is_better":true,"dimensions":{"quality":{"meaning":"q"},
	  "speed":{"meaning":"s"},"price":{"meaning":"p"},"privacy":{"meaning":"pr"}}},
	  "models":[{"id":"a","name":"A","kind":"local","provider":"x","context_tokens":8192,"min_memory_mib":4096,
	  "scores":{"quality":{"value":1,"basis":"editorial"},"speed":{"basis":"unknown"},"price":{"basis":"unknown"},"privacy":{"basis":"unknown"}},
	  "verification":{"status":"not-run"}}]}`
	if _, err := Decode([]byte(good)); err != nil {
		t.Fatalf("a valid list was refused: %v", err)
	}
	withExtra := strings.Replace(good, `"list_version":"2099.1.0"`, `"list_version":"2099.1.0","signed":true`, 1)
	if _, err := Decode([]byte(withExtra)); err == nil {
		t.Error("a list with an unknown field was accepted; unknown fields are refused so a mistyped field cannot be ignored")
	}
}

func ids(c *Comparison) []string {
	var out []string
	for _, cand := range c.Candidates {
		out = append(out, cand.ID)
	}
	return out
}

func containsSubstring(lines []string, want string) bool {
	for _, line := range lines {
		if strings.Contains(line, want) {
			return true
		}
	}
	return false
}
