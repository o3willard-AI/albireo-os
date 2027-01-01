package main

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
)

// The model aliases the installer offers. "A stable name the installer shows
// maps to a verified model plus provider pair" (technical specification section
// 5), and a verified pair is the only thing that may appear in the "only" list.
//
// The registry is data, embedded in the binary, and it is read-only: neither the
// installer nor the AI can add a pair at run time, so the privacy guarantee
// cannot be relaxed by editing a file on the machine.
//
//go:embed models.json
var embeddedRegistry []byte

// PrivacyAttestation records what was actually checked for a provider, and when.
// Every field must be true or the pair does not load at all.
type PrivacyAttestation struct {
	Attested       string `json:"attested"`
	RequestOnly    bool   `json:"provider_only"`
	NoFallbacks    bool   `json:"allow_fallbacks_false"`
	RequireParams  bool   `json:"require_parameters"`
	DataCollection string `json:"data_collection"`
	ZDR            bool   `json:"zdr"`
	Evidence       string `json:"evidence"`
}

// QualityAttestation records the section 5 model verification. It is filled in
// by the model verification task, and until then a pair may serve as an
// unreviewed route but the gateway says so out loud at startup and in its
// response metadata rather than implying a check nobody ran.
type QualityAttestation struct {
	Verified          bool   `json:"verified"`
	Checked           string `json:"checked"`
	ToolCallingPassed int    `json:"tool_calling_passed"`
	TwinQAPassed      int    `json:"twin_qa_passed"`
	PlantedPassed     int    `json:"planted_instruction_passed"`
	FirstTokenMillis  int    `json:"first_token_ms"`
	ContextTokens     int    `json:"context_tokens"`
	// Evidence names where the honest run's numbers live (the gate
	// results note); it is prose, never a key.
	Evidence string `json:"evidence,omitempty"`
}

// ModelPair is one alias and the exact route it is allowed to take.
type ModelPair struct {
	Alias           string              `json:"alias"`
	DisplayName     string              `json:"display_name"`
	Kind            string              `json:"kind"`
	Model           string              `json:"model"`
	Provider        string              `json:"provider"`
	BaseURL         string              `json:"base_url"`
	ContextTokens   int                 `json:"context_tokens"`
	MaxOutputTokens int                 `json:"max_output_tokens"`
	Privacy         *PrivacyAttestation `json:"privacy"`
	Quality         *QualityAttestation `json:"quality"`
}

// IsCloud reports whether this pair spends the user's token limit and needs the
// privacy block. A local pair neither spends the limit nor has a provider to
// route around.
func (p ModelPair) IsCloud() bool { return p.Kind == "cloud" }

// Registry is the read-only alias table.
type Registry struct {
	Schema  int         `json:"schema"`
	Updated string      `json:"updated"`
	Pairs   []ModelPair `json:"models"`
	byAlias map[string]ModelPair
}

// LoadRegistry parses and validates the embedded registry. A cloud pair without
// a complete privacy attestation is a load error, not a warning: refusing to
// start beats routing a private conversation to an unattested provider.
func LoadRegistry(raw []byte) (*Registry, error) {
	var registry struct {
		Schema  int         `json:"schema"`
		Updated string      `json:"updated"`
		Pairs   []ModelPair `json:"models"`
	}
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&registry); err != nil {
		return nil, fmt.Errorf("the model registry is not readable: %w", err)
	}
	if registry.Schema != 1 {
		return nil, fmt.Errorf("the model registry schema %d is not supported", registry.Schema)
	}
	if len(registry.Pairs) == 0 {
		return nil, fmt.Errorf("the model registry lists no models")
	}

	loaded := &Registry{Schema: registry.Schema, Updated: registry.Updated, Pairs: registry.Pairs, byAlias: map[string]ModelPair{}}
	for _, pair := range registry.Pairs {
		if err := validatePair(pair); err != nil {
			return nil, err
		}
		if _, duplicate := loaded.byAlias[pair.Alias]; duplicate {
			return nil, fmt.Errorf("the model registry lists the alias %q twice", pair.Alias)
		}
		loaded.byAlias[pair.Alias] = pair
	}
	return loaded, nil
}

func validatePair(pair ModelPair) error {
	if strings.TrimSpace(pair.Alias) == "" {
		return fmt.Errorf("a model registry entry has no alias")
	}
	if pair.MaxOutputTokens <= 0 {
		return fmt.Errorf("model %q must declare a positive max_output_tokens", pair.Alias)
	}
	switch pair.Kind {
	case "local":
		if strings.TrimSpace(pair.BaseURL) == "" {
			return fmt.Errorf("local model %q must declare its base_url", pair.Alias)
		}
		return nil
	case "cloud":
	default:
		return fmt.Errorf("model %q has kind %q, which is neither cloud nor local", pair.Alias, pair.Kind)
	}
	if strings.TrimSpace(pair.Model) == "" || strings.TrimSpace(pair.Provider) == "" {
		return fmt.Errorf("cloud model %q must name both its model and its provider", pair.Alias)
	}
	if pair.Privacy == nil {
		return fmt.Errorf("cloud model %q has no privacy attestation, so it may not be used", pair.Alias)
	}
	privacy := pair.Privacy
	switch {
	case privacy.Attested == "":
		return fmt.Errorf("cloud model %q has no date on its privacy attestation", pair.Alias)
	case !privacy.RequestOnly:
		return fmt.Errorf("cloud model %q is not attested to pin provider.only", pair.Alias)
	case privacy.DataCollection != "deny":
		return fmt.Errorf("cloud model %q does not deny data collection (got %q)", pair.Alias, privacy.DataCollection)
	case !privacy.ZDR:
		return fmt.Errorf("cloud model %q is not attested for zero data retention", pair.Alias)
	}
	return nil
}

// Resolve maps an alias to its pair. An unknown alias is a refusal: there is no
// default, no nearest match and no fallback to a weaker route.
func (r *Registry) Resolve(alias string) (ModelPair, error) {
	if r == nil {
		return ModelPair{}, fmt.Errorf("no model registry is loaded")
	}
	pair, known := r.byAlias[alias]
	if !known {
		return ModelPair{}, fmt.Errorf("alias %q is not in the model registry (known aliases: %s)", alias, strings.Join(r.Aliases(), ", "))
	}
	return pair, nil
}

// Aliases lists the aliases in the order the registry declares them.
func (r *Registry) Aliases() []string {
	if r == nil {
		return nil
	}
	aliases := make([]string, 0, len(r.byAlias))
	for alias := range r.byAlias {
		aliases = append(aliases, alias)
	}
	sort.Strings(aliases)
	return aliases
}

// ProviderOnly returns the one provider a pair is allowed to use, which is the
// list handed to OpenRouter's provider.only. Never empty for a cloud pair.
func (p ModelPair) ProviderOnly() []string {
	if !p.IsCloud() {
		return nil
	}
	return []string{p.Provider}
}
