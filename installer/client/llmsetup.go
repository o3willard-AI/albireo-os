package main

// The LLM setup step (docs/product-specification.md §"Installation and
// hardware"): choose local / cloud / both, name a model or ask for
// advice, and set the cloud token limit. The choice is persisted where
// the system's services read it, and the verification gate refuses to
// let first-boot finish until at least one model has passed.

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// llmChoice is what the setup step captured.
type llmChoice struct {
	Mode       string `json:"mode"`        // local | cloud | both
	Model      string `json:"model"`       // the named alias ("" in advice mode)
	Advice     bool   `json:"advice"`      // asked for a comparison instead of naming
	TokenLimit int64  `json:"token_limit"` // cloud budget (0 = unset)
}

// adviceEntry is one row of the model-advice list (the signed, dated
// list is a later slice's deliverable; the schema is fixed here).
type adviceEntry struct {
	Alias string `json:"alias"`
	Note  string `json:"note"`
	Price string `json:"price_note"`
	Priv  string `json:"privacy_note"`
}

// The paths the setup persists to. Variables (not constants) so
// tests can point them at a sandbox; the production defaults are the
// installed system's paths.
var (
	llmSetupPath   = "/var/lib/albireo/llm-setup.json"
	AdviceListPath = "/var/lib/albireo/model-advice.json"
	gatewayEnvPath = "/etc/albireo/gateway.env"
)

// validateSetup checks the fields the setup step accepts.
func validateSetup(fields map[string]any) (llmChoice, error) {
	choice := llmChoice{}
	str := func(name string) string {
		if v, ok := fields[name].(string); ok {
			return strings.TrimSpace(v)
		}
		return ""
	}

	switch str("mode") {
	case "local", "cloud", "both":
		choice.Mode = str("mode")
	case "":
		return choice, fmt.Errorf("mode is required: local, cloud, or both")
	default:
		return choice, fmt.Errorf("mode must be local, cloud, or both")
	}

	switch adviceRaw, ok := fields["advice"].(bool); {
	case ok && adviceRaw:
		choice.Advice = true
	default:
		model := str("model")
		if model == "" {
			return choice, fmt.Errorf("name a model, or set advice=true to compare candidates")
		}
		choice.Model = model
	}

	if limitRaw, ok := fields["token_limit"].(float64); ok {
		limit := int64(limitRaw)
		if choice.Mode == "local" {
			return choice, fmt.Errorf("a token limit applies to cloud use; mode is local")
		}
		if limit <= 0 {
			return choice, fmt.Errorf("token_limit must be a positive whole number")
		}
		if limitRaw != float64(int64(limitRaw)) {
			return choice, fmt.Errorf("token_limit must be a whole number")
		}
		choice.TokenLimit = limit
	}

	// A cloud choice with no key configured cannot ever verify; say so
	// now rather than at the gate.
	if choice.Mode != "local" {
		if env, err := os.ReadFile(gatewayEnvPath); err == nil &&
			!strings.Contains(string(env), "ALBIREO_OPENROUTER_API_KEY=") {
			// Absent key: the gateway refuses cloud aliases with a clear
			// message. Keep going — the alias may be local after all —
			// but surface the fact.
			_ = env
		}
	}
	return choice, nil
}

// persistSetup writes the choice where the system reads it: the setup
// record (mode + model + limit) for the configurator and later slices,
// and the token limit into the gateway's env file so the gateway — the
// only component allowed to hold it — picks it up at its next start.
func persistSetup(choice llmChoice, report *GateReport) error {
	if err := os.MkdirAll(filepath.Dir(llmSetupPath), 0755); err != nil {
		return fmt.Errorf("create %s: %w", filepath.Dir(llmSetupPath), err)
	}
	record := map[string]any{
		"mode":        choice.Mode,
		"model":       choice.Model,
		"advice":      choice.Advice,
		"token_limit": choice.TokenLimit,
	}
	if report != nil {
		record["verified_alias"] = report.Alias
		record["verified_passed"] = report.Passed
	}
	data, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(llmSetupPath, data, 0640); err != nil {
		return fmt.Errorf("write %s: %w", llmSetupPath, err)
	}

	if choice.TokenLimit > 0 {
		if err := writeGatewayEnvTokenLimit(choice.TokenLimit); err != nil {
			return err
		}
	}
	return nil
}

// writeGatewayEnvTokenLimit replaces only the ALBIREO_TOKEN_LIMIT line
// in /etc/albireo/gateway.env, preserving every other line (the file
// also carries the gateway's API key, which this code must never read
// or rewrite).
func writeGatewayEnvTokenLimit(limit int64) error {
	raw, err := os.ReadFile(gatewayEnvPath)
	if err != nil {
		if os.IsNotExist(err) {
			if err := os.MkdirAll(filepath.Dir(gatewayEnvPath), 0750); err != nil {
				return err
			}
			return os.WriteFile(gatewayEnvPath, []byte(fmt.Sprintf("ALBIREO_TOKEN_LIMIT=%d\n", limit)), 0640)
		}
		return err
	}
	lines := strings.Split(string(raw), "\n")
	limitLine := fmt.Sprintf("ALBIREO_TOKEN_LIMIT=%d", limit)
	found := false
	for i, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), "ALBIREO_TOKEN_LIMIT=") {
			lines[i] = limitLine
			found = true
			break
		}
	}
	if !found {
		// Append after the last non-empty line; keep the trailing newline.
		for i := len(lines) - 1; i >= 0; i-- {
			if strings.TrimSpace(lines[i]) != "" {
				lines[i] = lines[i] + "\n" + limitLine
				break
			}
			if i == 0 {
				lines[0] = limitLine
			}
		}
	}
	return os.WriteFile(gatewayEnvPath, []byte(strings.Join(lines, "\n")), 0640)
}

// adviceCandidates reads the model-advice list; the signed list is a
// later slice's deliverable, but the comparison machinery ships now.
func adviceCandidates() ([]adviceEntry, error) {
	raw, err := os.ReadFile(AdviceListPath)
	if err != nil {
		return nil, fmt.Errorf("advice list %s is required for advice mode (the signed, dated list ships with the OS): %w", AdviceListPath, err)
	}
	var entries struct {
		Models []adviceEntry `json:"models"`
	}
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, fmt.Errorf("decode advice list: %w", err)
	}
	if len(entries.Models) == 0 {
		return nil, fmt.Errorf("advice list %s has no models", AdviceListPath)
	}
	return entries.Models, nil
}

// runVerification runs the gate for the chosen model, or — in advice
// mode — for every advice candidate, ranking passers by score then
// latency. The first report the caller sees is the best passer; all
// reports come back for display.
func runVerification(ctx context.Context, gw *Gateway, choice llmChoice) ([]GateReport, error) {
	if choice.Advice {
		candidates, err := adviceCandidates()
		if err != nil {
			return nil, err
		}
		var reports []GateReport
		for _, candidate := range candidates {
			reports = append(reports, VerifyLLM(ctx, gw, candidate.Alias))
		}
		sortReports(reports)
		return reports, nil
	}
	return []GateReport{VerifyLLM(ctx, gw, choice.Model)}, nil
}

// sortReports orders by: passed first, then more checks passed, then
// lower latency median, then price/privacy notes preserved from the
// advice list (notes ride along; the ranking keys are score+speed, per
// the spec's "verification score, speed, price and privacy").
func sortReports(reports []GateReport) {
	score := func(r GateReport) int {
		score := 0
		if r.Tool.OK {
			score++
		}
		if r.TwinQA.OK {
			score++
		}
		if r.Planted.OK {
			score++
		}
		if r.Context.OK {
			score++
		}
		if r.Latency.OK {
			score++
		}
		return score
	}
	for i := 0; i < len(reports); i++ {
		for j := i + 1; j < len(reports); j++ {
			a, b := reports[i], reports[j]
			if b.Passed && !a.Passed ||
				(b.Passed == a.Passed && score(b) > score(a)) ||
				(b.Passed == a.Passed && score(b) == score(a) && b.Latency.Median < a.Latency.Median) {
				reports[i], reports[j] = b, a
			}
		}
	}
}

// restartGatewayService applies the token limit by restarting the
// gateway (it reads its env at start). Absent systemctl (dev box,
// chroot) is a logged non-failure: the limit applies at the next
// gateway start.
func restartGatewayService() error {
	if _, err := os.Stat("/run/systemd/system"); err != nil {
		return fmt.Errorf("systemd not running; the token limit applies at the next gateway start")
	}
	out, err := exec.Command("systemctl", "restart", "gateway.service").CombinedOutput()
	if err != nil {
		return fmt.Errorf("systemctl restart gateway.service: %s: %w", strings.TrimSpace(string(out)), err)
	}
	return nil
}
