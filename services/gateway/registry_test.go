package main

import (
	"strings"
	"testing"
)

func validCloudRegistry(model, provider string) string {
	return `{
	  "schema": 1,
	  "updated": "2026-12-28",
	  "models": [
	    {
	      "alias": "quick-cloud",
	      "display_name": "A cloud model",
	      "kind": "cloud",
	      "model": "` + model + `",
	      "provider": "` + provider + `",
	      "context_tokens": 128000,
	      "max_output_tokens": 1024,
	      "privacy": {
	        "attested": "2026-12-28",
	        "provider_only": true,
	        "allow_fallbacks_false": true,
	        "require_parameters": true,
	        "data_collection": "deny",
	        "zdr": true,
	        "evidence": "checked"
	      },
	      "quality": null
	    }
	  ]
	}`
}

func TestTheShippedRegistryResolvesTheAliasesTheInstallerShows(t *testing.T) {
	registry, err := LoadRegistry(embeddedRegistry)
	if err != nil {
		t.Fatalf("the embedded registry must load: %v", err)
	}
	pair, err := registry.Resolve("quick-cloud")
	if err != nil {
		t.Fatalf("quick-cloud must resolve: %v", err)
	}
	// The alias-to-route mapping is data, so it is asserted as data: a quiet edit
	// to models.json that pointed this alias somewhere else would fail here.
	if pair.Model != "openai/gpt-4o-mini" || pair.Provider != "OpenAI" {
		t.Fatalf("quick-cloud must map to openai/gpt-4o-mini via OpenAI, got %s via %s", pair.Model, pair.Provider)
	}
	if !pair.IsCloud() {
		t.Fatalf("quick-cloud must be a cloud model")
	}
	// "A verified model plus provider pair is the only thing allowed in only."
	if only := pair.ProviderOnly(); len(only) != 1 || only[0] != "OpenAI" {
		t.Fatalf("the only list must hold exactly the attested provider, got %v", only)
	}
	if pair.Privacy == nil || pair.Privacy.DataCollection != "deny" || !pair.Privacy.ZDR || !pair.Privacy.RequestOnly || !pair.Privacy.NoFallbacks {
		t.Fatalf("the shipped cloud pair must carry the strict privacy attestation, got %+v", pair.Privacy)
	}

	local, err := registry.Resolve("local-small")
	if err != nil {
		t.Fatalf("local-small must resolve: %v", err)
	}
	if local.IsCloud() || local.BaseURL == "" {
		t.Fatalf("local-small must be a local pair with a base URL, got %+v", local)
	}
}

func TestAnUnknownAliasIsRefusedRatherThanApproximated(t *testing.T) {
	registry, err := LoadRegistry([]byte(validCloudRegistry("openai/gpt-4o-mini", "OpenAI")))
	if err != nil {
		t.Fatalf("the reference registry must load: %v", err)
	}
	_, err = registry.Resolve("quick-claud")
	if err == nil {
		t.Fatal("an unknown alias must be refused")
	}
	if !strings.Contains(err.Error(), "quick-cloud") {
		t.Fatalf("the refusal should name the aliases that do exist, got %v", err)
	}
}

func TestEveryCloudPairMustCarryTheFullPrivacyAttestation(t *testing.T) {
	cases := map[string]struct {
		registry string
		want     string
	}{
		"no attestation at all": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"privacy": {
	        "attested": "2026-12-28",
	        "provider_only": true,
	        "allow_fallbacks_false": true,
	        "require_parameters": true,
	        "data_collection": "deny",
	        "zdr": true,
	        "evidence": "checked"
	      }`, `"privacy": null`, 1),
			want: "no privacy attestation",
		},
		"data collection not denied": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"data_collection": "deny"`, `"data_collection": "allow"`, 1),
			want:     "does not deny data collection",
		},
		"zero data retention missing": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"zdr": true`, `"zdr": false`, 1),
			want:     "zero data retention",
		},
		"provider pinning not attested": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"provider_only": true`, `"provider_only": false`, 1),
			want:     "provider.only",
		},
		"no date": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"attested": "2026-12-28"`, `"attested": ""`, 1),
			want:     "no date",
		},
		"no provider named": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"provider": "p"`, `"provider": ""`, 1),
			want:     "must name both its model and its provider",
		},
		"no output ceiling": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"max_output_tokens": 1024`, `"max_output_tokens": 0`, 1),
			want:     "positive max_output_tokens",
		},
		"unknown kind": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"kind": "cloud"`, `"kind": "remote"`, 1),
			want:     "neither cloud nor local",
		},
		"unknown field": {
			registry: strings.Replace(validCloudRegistry("m", "p"), `"max_output_tokens": 1024,`, `"max_output_tokens": 1024, "provider_hint": "anything",`, 1),
			want:     "not readable",
		},
		"duplicate alias": {
			registry: `{"schema":1,"updated":"x","models":[
			  {"alias":"a","kind":"local","model":"m","base_url":"http://127.0.0.1:1/v1","max_output_tokens":10},
			  {"alias":"a","kind":"local","model":"m","base_url":"http://127.0.0.1:1/v1","max_output_tokens":10}]}`,
			want: "twice",
		},
		"local without a base url": {
			registry: `{"schema":1,"updated":"x","models":[
			  {"alias":"a","kind":"local","model":"m","max_output_tokens":10}]}`,
			want: "base_url",
		},
	}
	for name, testCase := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := LoadRegistry([]byte(testCase.registry))
			if err == nil {
				t.Fatalf("this registry must be refused")
			}
			if !strings.Contains(err.Error(), testCase.want) {
				t.Fatalf("the refusal should mention %q, got %v", testCase.want, err)
			}
		})
	}
}

func TestEveryCloudPairInTheShippedRegistryIsAttested(t *testing.T) {
	registry, err := LoadRegistry(embeddedRegistry)
	if err != nil {
		t.Fatalf("the embedded registry must load: %v", err)
	}
	cloud := 0
	for _, pair := range registry.Pairs {
		if !pair.IsCloud() {
			continue
		}
		cloud++
		if pair.Privacy == nil || pair.Privacy.Attested == "" || pair.Privacy.DataCollection != "deny" || !pair.Privacy.ZDR {
			t.Fatalf("cloud alias %q is not fully attested", pair.Alias)
		}
	}
	if cloud == 0 {
		t.Fatal("the registry must offer at least one cloud alias for the installer to show")
	}
}
