package features

import (
	_ "embed"
	"encoding/json"
	"fmt"
)

//go:embed registry.json
var registryJSON []byte

type Registry struct {
	SchemaVersion       int       `json:"schemaVersion"`
	SpecificationSHA256 string    `json:"specificationSHA256"`
	Features            []Feature `json:"features"`
}

type Feature struct {
	ID                  string   `json:"id"`
	Name                string   `json:"name"`
	Requirement         string   `json:"requirement"`
	Area                string   `json:"area"`
	Dependencies        []string `json:"dependencies"`
	Compatibility       string   `json:"compatibility"`
	AcceptanceCriteria  []string `json:"acceptanceCriteria"`
	GitHubIssue         string   `json:"githubIssue,omitempty"`
	RequiredPermissions struct {
		PlatformRole               string   `json:"platformRole"`
		ProviderPrivileges         []string `json:"providerPrivileges"`
		ProviderPrivilegesVerified bool     `json:"providerPrivilegesVerified"`
	} `json:"requiredPermissions"`
	SupportedVersions  []string `json:"supportedVersions"`
	Status             string   `json:"status"`
	TestStatus         string   `json:"testStatus"`
	ValidationEvidence []string `json:"validationEvidence"`
	DeliveryTrack      string   `json:"deliveryTrack"`
}

func Load() (Registry, error) {
	var registry Registry
	if err := json.Unmarshal(registryJSON, &registry); err != nil {
		return Registry{}, fmt.Errorf("decode feature registry: %w", err)
	}
	if registry.SchemaVersion != 1 || len(registry.Features) != 100 || len(registry.SpecificationSHA256) != 64 {
		return Registry{}, fmt.Errorf("invalid feature registry metadata")
	}
	for index, feature := range registry.Features {
		expectedID := fmt.Sprintf("%03d", index+1)
		if feature.ID != expectedID || feature.Requirement == "" || feature.Name == "" || feature.Area == "" ||
			len(feature.Dependencies) == 0 || feature.RequiredPermissions.PlatformRole == "" || feature.TestStatus == "" ||
			feature.Compatibility == "" || len(feature.AcceptanceCriteria) == 0 ||
			feature.SupportedVersions == nil || feature.ValidationEvidence == nil {
			return Registry{}, fmt.Errorf("incomplete feature entry %s", expectedID)
		}
		switch feature.Status {
		case "Not implemented", "In development", "Experimental", "Unsupported on current environment", "Implemented":
		case "Production validated":
			if len(feature.ValidationEvidence) == 0 || len(feature.SupportedVersions) == 0 {
				return Registry{}, fmt.Errorf("missing production evidence for %s", expectedID)
			}
		default:
			return Registry{}, fmt.Errorf("invalid status for %s", expectedID)
		}
		if (feature.ID == "053" && feature.DeliveryTrack != "R&D") ||
			(feature.ID != "053" && feature.DeliveryTrack != "Product") {
			return Registry{}, fmt.Errorf("invalid delivery track for %s", expectedID)
		}
	}
	return registry, nil
}
