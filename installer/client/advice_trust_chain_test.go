package main

// The first-boot consumer's trust chain (wi-albireo-18).
//
// Advice mode must read the release's model-advice list THROUGH
// modeladvice.Load: the canonical byte form, the digest recorded in the
// manifest beside the file, and the digest compiled into this binary all have
// to agree before a single candidate reaches the comparison — and the file has
// to be named the way the manifest records it, because the verification matches
// on the name.
//
// Every fixture here is written from the release's OWN list. A hand-rolled
// fixture cannot pass the compiled-in pin, which is exactly why the old
// placeholder list had to go: the pin is what makes an edited list on an
// installed machine a refusal instead of a suggestion.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/o3willard-AI/albireo-os/installer/client/modeladvice"
)

// shippedAdviceBytes is the list this build ships, as compiled in.
func shippedAdviceBytes(t *testing.T) []byte {
	t.Helper()
	data := modeladvice.EmbeddedBytes()
	if len(data) == 0 {
		t.Fatal("this build carries no embedded advice list: the trust chain has nothing to read")
	}
	return data
}

// writeShippedAdviceList lays the release's own list and its manifest into dir
// the way install-services.sh lays them into /var/lib/albireo.
func writeShippedAdviceList(t *testing.T, dir string) string {
	t.Helper()
	data := shippedAdviceBytes(t)
	path := filepath.Join(dir, modeladvice.ListFile)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	manifest := fmt.Sprintf("%s  %s\n", modeladvice.Digest(data), modeladvice.ListFile)
	if err := os.WriteFile(filepath.Join(dir, modeladvice.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	return path
}

// withAdviceListAt points the consumer at a sandbox copy for one test.
func withAdviceListAt(t *testing.T, path string) {
	t.Helper()
	old := AdviceListPath
	AdviceListPath = path
	t.Cleanup(func() { AdviceListPath = old })
}

// rewriteManifest recomputes the manifest for whatever is on disk, which is the
// attacker's best attempt: it makes the manifest agree with the tampered list.
func rewriteManifest(t *testing.T, dir string, data []byte) {
	t.Helper()
	manifest := fmt.Sprintf("%s  %s\n", modeladvice.Digest(data), modeladvice.ListFile)
	if err := os.WriteFile(filepath.Join(dir, modeladvice.ManifestFile), []byte(manifest), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, modeladvice.ListFile), data, 0644); err != nil {
		t.Fatal(err)
	}
}

// TestAdviceCandidatesComeFromTheSealedList pins the wiring and the mapping.
//
// Mutation-check rationale: this fails if adviceCandidates stops mapping the
// list's models (aliases, order, notes) — e.g. deleting adviceEntryFromModel's
// Price/Priv mapping leaves the fields empty, and taking the models from
// anywhere but Load changes the alias set. It does NOT fail if the Load call is
// replaced by a plain file read (the shipped bytes are valid), which is why the
// tamper test below and the source guard at the end of this file exist.
func TestAdviceCandidatesComeFromTheSealedList(t *testing.T) {
	dir := t.TempDir()
	withAdviceListAt(t, writeShippedAdviceList(t, dir))

	// The same file read through the package: the candidates must be that list.
	sealed, err := modeladvice.Load(AdviceListPath)
	if err != nil {
		t.Fatalf("the release's own list did not verify: %v", err)
	}
	candidates, err := adviceCandidates()
	if err != nil {
		t.Fatalf("advice mode refused the release's own list: %v", err)
	}
	if len(candidates) != len(sealed.Models) {
		t.Fatalf("advice mode produced %d candidates for a %d-model list", len(candidates), len(sealed.Models))
	}
	for i, model := range sealed.Models {
		got := candidates[i]
		if got.Alias != model.ID {
			t.Errorf("candidate %d is %q, want the list's id %q", i, got.Alias, model.ID)
		}
		if strings.TrimSpace(got.Note) == "" || strings.TrimSpace(got.Price) == "" || strings.TrimSpace(got.Priv) == "" {
			t.Errorf("candidate %q is missing a display note: %+v", got.Alias, got)
		}
		switch model.Kind {
		case modeladvice.KindLocal:
			if !strings.Contains(got.Price, "no metered cost") {
				t.Errorf("local candidate %q price note %q does not say it runs on this computer", got.Alias, got.Price)
			}
		case modeladvice.KindCloud:
			if !strings.Contains(got.Price, model.Pricing.QuotedOn) || !strings.Contains(got.Price, model.Pricing.InputPerMTok) {
				t.Errorf("cloud candidate %q price note %q does not carry the quoted price and date", got.Alias, got.Price)
			}
		}
	}

	// A model the list leaves unscored must say so, not render a 0. No model in
	// this release's list is unscored, so the rule is checked on a model that is
	// (a vacuous loop over the shipped list would assert nothing).
	unscored := modeladvice.Model{
		ID:     "unscored-model",
		Scores: modeladvice.ModelScores{Privacy: modeladvice.Score{Basis: modeladvice.BasisUnknown}},
	}
	if note := advicePrivacyNote(unscored); !strings.Contains(note, "not scored") {
		t.Errorf("an unscored model's privacy note is %q, want it to say it is not scored", note)
	}
	scored := modeladvice.Model{
		ID: "scored-model",
		Scores: modeladvice.ModelScores{Privacy: modeladvice.Score{
			Value: intPtr(60), Basis: modeladvice.BasisEditorial, Note: "provider sees the prompts",
		}},
	}
	if note := advicePrivacyNote(scored); !strings.Contains(note, "60/100") || !strings.Contains(note, "provider sees the prompts") {
		t.Errorf("a scored model's privacy note is %q, want the number with its note", note)
	}
}

// intPtr is the pointer the Score type needs for a value.
func intPtr(v int) *int { return &v }

// TestAdviceDisplayNotesHandleWhatTheListMayOmit covers the two branches the
// shipped list does not exercise: a model with no note (the display must not go
// blank) and a cloud model with no recorded price. Both are reachable for any
// list this build might read, so they are asserted on constructed models rather
// than left to the shipped data.
//
// Mutation-check rationale: fails if adviceEntryFromModel drops its name
// fallback or if advicePriceNote drops its unpriced branch.
func TestAdviceDisplayNotesHandleWhatTheListMayOmit(t *testing.T) {
	unnamed := adviceEntryFromModel(modeladvice.Model{ID: "no-notes", Name: "Qwen2.5 Something"})
	if unnamed.Note != "Qwen2.5 Something" {
		t.Errorf("a model with no note renders %q, want its name", unnamed.Note)
	}
	unpriced := advicePriceNote(modeladvice.Model{ID: "cloud-no-price", Kind: modeladvice.KindCloud})
	if !strings.Contains(unpriced, "no price recorded") {
		t.Errorf("a cloud model with no price renders %q, want it to say no price is recorded", unpriced)
	}
}

// TestAdviceCandidatesRefuseATamperedList is the [DONE] gate's third item: an
// edited list is refused with the digest error even when the manifest beside it
// was edited to match, because the digest compiled into this binary cannot be.
//
// Mutation-check rationale: this fails if adviceCandidates reads the list
// itself (the tampered bytes decode fine) or if Load stops consulting the pin.
func TestAdviceCandidatesRefuseATamperedList(t *testing.T) {
	dir := t.TempDir()
	listPath := writeShippedAdviceList(t, dir)
	withAdviceListAt(t, listPath)

	// Edit one candidate's quality score, keeping the file in canonical form so
	// the canonical check cannot be what refuses it.
	raw, err := os.ReadFile(listPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	models, ok := doc["models"].([]any)
	if !ok || len(models) == 0 {
		t.Fatalf("the shipped list has no models array: %T", doc["models"])
	}
	first, ok := models[0].(map[string]any)
	if !ok {
		t.Fatalf("models[0] is %T", models[0])
	}
	scores, ok := first["scores"].(map[string]any)
	if !ok {
		t.Fatalf("models[0].scores is %T", first["scores"])
	}
	quality, ok := scores["quality"].(map[string]any)
	if !ok {
		t.Fatalf("models[0].scores.quality is %T", scores["quality"])
	}
	quality["value"] = 99
	tampered, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	tampered = append(tampered, '\n')

	if _, canonical, err := modeladvice.CanonicalFormBytes(tampered); err != nil || !canonical {
		t.Fatalf("the tampered fixture is not canonical (ok=%v err=%v), so this test would pass for the wrong reason", canonical, err)
	}
	// The attacker rewrites the list AND brings the manifest along.
	rewriteManifest(t, dir, tampered)

	_, err = adviceCandidates()
	if err == nil {
		t.Fatal("advice mode accepted a tampered list whose manifest was rewritten to match — the pin is not enforced")
	}
	var digestErr *modeladvice.DigestError
	if !errors.As(err, &digestErr) {
		t.Fatalf("the refusal is %v, want a digest error naming the mismatch", err)
	}
	if !strings.Contains(digestErr.Where, "pin") {
		t.Errorf("the refusal came from %q, want the compiled-in pin: the manifest was rewritten to match", digestErr.Where)
	}
	if !strings.Contains(err.Error(), AdviceListPath) {
		t.Errorf("the refusal does not name the file the person must look at: %v", err)
	}

	// And the real consumer path surfaces it: first-boot's verify step in advice
	// mode must refuse rather than compare a tampered list.
	standin := newStandinGatewayServing(t, "good", "local-small")
	fb := NewFirstBoot(NewProvd("/nonexistent/provd.socket"), newGateway(standin.socket), NewEventLog(50))
	applySetup(t, fb, map[string]any{"mode": "local", "advice": true})
	verifyErr := fb.ApplyFirstBoot(context.Background(), "verify", map[string]any{})
	if verifyErr == nil {
		t.Fatal("first-boot verified a tampered advice list")
	}
	if !strings.Contains(verifyErr.Error(), "does not match the digest") {
		t.Errorf("the verify step's refusal is %q, want the digest mismatch", verifyErr)
	}
	if fb.verified != nil {
		t.Errorf("first-boot recorded a verified model from a tampered list: %+v", fb.verified)
	}
}

// TestAdviceCandidatesRefuseAReformattedList covers the other half of the chain:
// the digest is over the file's bytes, so a reformat (equal JSON, different
// bytes) is a difference, not a repair.
//
// Mutation-check rationale: fails if CanonicalFormBytes stops being consulted,
// because the reformatted file has a valid shape and would otherwise decode.
func TestAdviceCandidatesRefuseAReformattedList(t *testing.T) {
	dir := t.TempDir()
	listPath := writeShippedAdviceList(t, dir)
	withAdviceListAt(t, listPath)

	raw, err := os.ReadFile(listPath)
	if err != nil {
		t.Fatal(err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	// Same data, four-space indent: still valid JSON, no longer the bytes the
	// manifest and the pin describe.
	reformatted, err := json.MarshalIndent(doc, "", "    ")
	if err != nil {
		t.Fatal(err)
	}
	rewriteManifest(t, dir, append(reformatted, '\n'))

	if _, err := adviceCandidates(); !errors.Is(err, modeladvice.ErrNotCanonical) {
		t.Fatalf("a reformatted list was not refused as non-canonical: %v", err)
	}
}

// TestAdviceListFileNameMustMatchTheManifest pins the second defect this slice
// fixes: the trust chain matches the file name recorded in the manifest, so the
// list must be installed under the name the manifest uses. wi-albireo-17 staged
// it as model-advice.json beside an unchanged manifest, which made verification
// fail for a reason that looks nothing like a rename.
//
// Mutation-check rationale: fails if AdviceListPath's base name drifts from
// modeladvice.ListFile, or if the packaging scripts go back to staging the file
// under a different name (the scripts are scanned with comment lines skipped,
// so a comment that merely mentions the old name is not a hit).
func TestAdviceListFileNameMustMatchTheManifest(t *testing.T) {
	if base := filepath.Base(AdviceListPath); base != modeladvice.ListFile {
		t.Fatalf("AdviceListPath is %s, but the manifest records %s", AdviceListPath, modeladvice.ListFile)
	}

	// The falsification: the same bytes under the renamed path are refused by
	// name, which is the failure wi-albireo-17 would have shipped.
	dir := t.TempDir()
	writeShippedAdviceList(t, dir)
	renamed := filepath.Join(dir, "model-advice.json")
	if err := os.WriteFile(renamed, shippedAdviceBytes(t), 0644); err != nil {
		t.Fatal(err)
	}
	withAdviceListAt(t, renamed)
	err := func() error {
		_, err := adviceCandidates()
		return err
	}()
	if err == nil || !strings.Contains(err.Error(), "records a digest for") {
		t.Fatalf("a renamed list was not refused by name: %v", err)
	}
	if !strings.Contains(err.Error(), modeladvice.ListFile) {
		t.Errorf("the refusal does not name %s: %v", modeladvice.ListFile, err)
	}

	// And the packaging has to MOVE both files TO the canonical path — being
	// named in an `if [ -f ... ]` guard is not installing it (the first version
	// of this check passed while the installer's manifest line was deleted), and
	// naming the source is not installing it either, so the destination is
	// matched explicitly.
	scripts := []struct {
		path string
		verb string
		dest string // the directory each script installs into
	}{
		{"installer/build-services.sh", "cp ", "$STAGE/model-advice/"},
		{"installer/install-services.sh", "install -m 0644", "$ROOT/var/lib/albireo/"},
	}
	for _, script := range scripts {
		raw, err := os.ReadFile(filepath.Join("..", "..", script.path))
		if err != nil {
			t.Fatalf("cannot read %s: %v", script.path, err)
		}
		lines := nonCommentLines(string(raw), "#")
		for _, name := range []string{modeladvice.ListFile, modeladvice.ManifestFile} {
			want := script.dest + name
			found := false
			for _, line := range lines {
				if strings.Contains(line, script.verb) && strings.Contains(line, want) {
					found = true
					break
				}
			}
			if !found {
				t.Errorf("%s never %s%s, so it is not installed under the name the manifest records",
					script.path, script.verb, want)
			}
		}
		if code := strings.Join(lines, "\n"); strings.Contains(code, "model-advice.json") {
			t.Errorf("%s still moves the list as model-advice.json, which the manifest does not record", script.path)
		}
	}
}

// TestAdviceModeSettlesOnACandidateTheGatewayServes proves the comparison still
// works end-to-end through the gateway: the stand-in's registry resolves one of
// the list's candidates, so that candidate must verify and be the settled one,
// while the others are still attempted (the list is not trimmed to passers).
//
// Mutation-check rationale: fails if the candidate aliases stop being sent to
// the gateway (nothing is asked for) or if runVerification stops ranking
// reports — the settled alias is read back out of the first-boot state.
func TestAdviceModeSettlesOnACandidateTheGatewayServes(t *testing.T) {
	dir := t.TempDir()
	withAdviceListAt(t, writeShippedAdviceList(t, dir))

	sealed, err := modeladvice.Load(AdviceListPath)
	if err != nil {
		t.Fatal(err)
	}
	served := sealed.Models[len(sealed.Models)-2].ID // a cloud candidate, not the first in the list
	standin := newStandinGatewayServing(t, "good", served)
	fb := NewFirstBoot(NewProvd("/nonexistent/provd.socket"), newGateway(standin.socket), NewEventLog(50))
	applySetup(t, fb, map[string]any{"mode": "both", "advice": true})

	if err := fb.ApplyFirstBoot(context.Background(), "verify", map[string]any{}); err != nil {
		t.Fatalf("advice mode failed with a servable candidate: %v", err)
	}
	if fb.verified == nil {
		t.Fatal("advice mode did not settle on a verified model")
	}
	if fb.verified.Alias != served {
		t.Errorf("advice mode settled on %q, want the candidate the gateway serves (%q)", fb.verified.Alias, served)
	}
	asked := map[string]bool{}
	standin.mu.Lock()
	for _, request := range standin.requests {
		asked[request.Alias] = true
	}
	standin.mu.Unlock()
	for _, model := range sealed.Models {
		if !asked[model.ID] {
			t.Errorf("the gateway was never asked for candidate %q — the list was trimmed instead of compared", model.ID)
		}
	}
}

// TestAdviceModeReportsCandidatesTheGatewayDoesNotServe is the honest state of
// the shipped registry: it resolves local-small, not the list's candidates, so
// each candidate fails with the gateway's own message and first-boot refuses
// with the ranked failures rather than inventing a winner.
func TestAdviceModeReportsCandidatesTheGatewayDoesNotServe(t *testing.T) {
	dir := t.TempDir()
	withAdviceListAt(t, writeShippedAdviceList(t, dir))

	standin := newStandinGateway(t, "good") // the shipped registry: local-small
	fb := NewFirstBoot(NewProvd("/nonexistent/provd.socket"), newGateway(standin.socket), NewEventLog(50))
	applySetup(t, fb, map[string]any{"mode": "local", "advice": true})

	err := fb.ApplyFirstBoot(context.Background(), "verify", map[string]any{})
	if err == nil {
		t.Fatal("advice mode settled on a verified model although the gateway serves none of the candidates")
	}
	if !strings.Contains(err.Error(), "no model passed verification") {
		t.Errorf("the refusal is %q, want the ranked failures", err)
	}
	if fb.verified != nil {
		t.Errorf("first-boot recorded %+v from candidates the gateway refused", fb.verified)
	}
	if finishErr := fb.ApplyFirstBoot(context.Background(), "finish", map[string]any{}); finishErr == nil {
		t.Error("first-boot finished with no verified model")
	}
}

// TestAdviceModeExplainsAMissingList keeps the pre-existing behaviour: advice
// mode without the list says which file is missing instead of comparing nothing.
func TestAdviceModeExplainsAMissingList(t *testing.T) {
	dir := t.TempDir()
	withAdviceListAt(t, filepath.Join(dir, "missing.json"))

	standin := newStandinGateway(t, "good")
	fb := NewFirstBoot(NewProvd("/nonexistent/provd.socket"), newGateway(standin.socket), NewEventLog(50))
	applySetup(t, fb, map[string]any{"mode": "local", "advice": true})

	err := fb.ApplyFirstBoot(context.Background(), "verify", map[string]any{})
	if err == nil || !strings.Contains(err.Error(), "advice list") {
		t.Errorf("advice mode without a list: %v", err)
	}
	if err != nil && !strings.Contains(err.Error(), "missing.json") {
		t.Errorf("the refusal does not name the missing file: %v", err)
	}

	// The manifest is required too: the list alone is not a trust chain.
	writeShippedAdviceList(t, dir)
	if err := os.Remove(filepath.Join(dir, modeladvice.ManifestFile)); err != nil {
		t.Fatal(err)
	}
	withAdviceListAt(t, filepath.Join(dir, modeladvice.ListFile))
	if _, err := adviceCandidates(); err == nil || !strings.Contains(err.Error(), modeladvice.ManifestFile) {
		t.Errorf("a list with no manifest was accepted, or the refusal hides the manifest: %v", err)
	}
}

// TestFirstBootAdvicePathDoesNotReadTheListItself is the source guard for the
// [DONE] gate's first item: the first-boot path must go through the trust chain,
// not around it. It reads the source, which is the only way to assert the
// ABSENCE of a direct read; comment lines are skipped so the prose that explains
// the rule cannot satisfy or break the check.
//
// Mutation-check rationale: re-introduce `os.ReadFile(AdviceListPath)` (or a
// json.Unmarshal of the list) in llmsetup.go and this fails; delete the
// modeladvice.Load call and it fails too.
func TestFirstBootAdvicePathDoesNotReadTheListItself(t *testing.T) {
	raw, err := os.ReadFile("llmsetup.go")
	if err != nil {
		t.Fatalf("cannot read the consumer's source: %v", err)
	}
	lines := nonCommentLines(string(raw), "//")
	code := strings.Join(lines, "\n")

	for i, line := range lines {
		if strings.Contains(line, "os.ReadFile(AdviceListPath)") {
			t.Errorf("llmsetup.go:%d reads the advice list directly — the trust chain is bypassed: %s", i+1, strings.TrimSpace(line))
		}
		if strings.Contains(line, "json.Unmarshal") {
			t.Errorf("llmsetup.go:%d decodes the advice list itself instead of asking modeladvice: %s", i+1, strings.TrimSpace(line))
		}
	}
	if !strings.Contains(code, "modeladvice.Load(AdviceListPath)") {
		t.Error("llmsetup.go does not load the advice list through modeladvice.Load")
	}
}

// nonCommentLines returns the source lines that are not comments, with blank
// lines dropped. It exists so a guard on the code's own text cannot be satisfied
// by the prose that explains the code (a real trap in these repos).
func nonCommentLines(source, marker string) []string {
	var out []string
	for _, line := range strings.Split(source, "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), marker) {
			continue
		}
		if strings.TrimSpace(line) == "" {
			continue
		}
		out = append(out, line)
	}
	return out
}
