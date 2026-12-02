package jobs

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"virtualization-platform/backend/agent"
	"virtualization-platform/backend/media"
)

func TestCatalogVMRefusesAnUnverifiedOrDifferentInstallationImage(t *testing.T) {
	const name = "ubuntu-server.iso"
	digest := strings.Repeat("a", 64)
	request, err := json.Marshal(CatalogVMRequest{Installation: ISOPublicRequest{Name: name, SHA256: digest}})
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range []media.Result{
		{Name: name, SHA256: digest, Policy: media.Permanent},
		{Name: name, SHA256: strings.Repeat("b", 64), Policy: media.Permanent, Verified: true},
		{Name: name, SHA256: digest, Policy: media.Temporary, Verified: true},
	} {
		job := Job{Request: request, InstallationMedia: &file}
		if _, err := (&Service{}).createVMWithMedia(t.Context(), job, ""); !errors.Is(err, agent.ErrProtocol) {
			t.Fatalf("unexpected result for %#v: %v", file, err)
		}
	}
}

func TestCatalogVMRefusesAnOlderAgentReceiptForSHA512(t *testing.T) {
	const name = "openSUSE-Leap.iso"
	digest := strings.Repeat("a", 64)
	digest512 := strings.Repeat("b", 128)
	request, err := json.Marshal(CatalogVMRequest{Installation: ISOPublicRequest{Name: name, SHA256: digest, SHA512: digest512}})
	if err != nil {
		t.Fatal(err)
	}
	for _, missingOrWrong := range []string{"", strings.Repeat("c", 128)} {
		result := media.Result{Name: name, SHA256: digest, SHA512: missingOrWrong, Policy: media.Permanent, Verified: true}
		job := Job{Request: request, InstallationMedia: &result}
		if _, err := (&Service{}).createVMWithMedia(t.Context(), job, ""); !errors.Is(err, agent.ErrProtocol) {
			t.Fatalf("a receipt without the specified SHA-512 reached provisioning: %v", err)
		}
	}
}

func TestCatalogVMRefusesAnISOReceiptWithoutPublisherVerification(t *testing.T) {
	const name = "alpine-virt.iso"
	digest := strings.Repeat("a", 64)
	signature := media.PublisherSignature{Fingerprint: media.AlpineISOSigner}
	request, err := json.Marshal(CatalogVMRequest{
		Installation: ISOPublicRequest{Name: name, SHA256: digest, Signature: &signature},
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, signer := range []string{"", strings.Repeat("A", 40)} {
		file := media.Result{Name: name, SHA256: digest, Policy: media.Permanent, Verified: true, Signer: signer}
		job := Job{Request: request, InstallationMedia: &file}
		if _, err := (&Service{}).createVMWithMedia(t.Context(), job, ""); !errors.Is(err, agent.ErrProtocol) {
			t.Fatalf("receipt without the requested ISO publisher reached provisioning: %v", err)
		}
	}
}
