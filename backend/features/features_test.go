package features

import (
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"
)

func TestRegistryMatchesSpecification(t *testing.T) {
	registry, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	specification, err := os.ReadFile("../../docs/specifikation.md")
	if err != nil {
		t.Fatal(err)
	}
	if actual := fmt.Sprintf("%x", sha256.Sum256(specification)); actual != registry.SpecificationSHA256 {
		t.Fatalf("registry specification hash %s differs from %s", registry.SpecificationSHA256, actual)
	}
	bounded := strings.SplitN(string(specification), "## 10. Samtlige 100", 2)
	if len(bounded) != 2 {
		t.Fatal("requirement section not found")
	}
	section := strings.SplitN(bounded[1], "## 11. Native Compute Engine", 2)[0]
	for _, feature := range registry.Features {
		requirementLine := fmt.Sprintf("\n| %s | %s | %s |", feature.ID, feature.Name, feature.Requirement)
		if !strings.Contains(section, requirementLine) {
			t.Errorf("feature %s does not match the specification", feature.ID)
		}
	}
}
