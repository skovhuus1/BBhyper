package catalog

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"virtualization-platform/backend/media"
)

func TestWindowsClientLinksUseMicrosoftLanguageChecksums(t *testing.T) {
	const official = "https://software.download.prss.microsoft.com/dbazure/Win11_26H2_Danish_x64.iso?fixture=short-lived"
	sum := strings.Repeat("a", 64)
	differentLanguage := strings.Repeat("b", 64)
	page := fmt.Sprintf(`<table>
		<tr><td>Danish 64-bit</td><td>%s</td></tr>
		<tr><td>Danish 32-bit</td><td>%s</td></tr>
		<tr><td>English 64-bit</td><td>%s</td></tr></table>`, strings.ToUpper(sum), differentLanguage, differentLanguage)
	offer := WindowsOffer{Version: "26H2", Product: "Windows 11", Languages: windowsClientLanguages([]byte(page))}
	if len(offer.Languages) != 2 {
		t.Fatalf("unexpected Microsoft languages: %+v", offer.Languages)
	}
	service := &Service{}
	request, err := service.prepareWindowsLink(t.Context(), offer, WindowsSelection{URL: official, Language: "Danish"})
	if err != nil || request.URL != official || request.SHA256 != sum || request.Name != "Win11_26H2_Danish_x64.iso" {
		t.Fatalf("unexpected official download: %+v, %v", request, err)
	}
	for _, invalid := range []string{
		strings.ReplaceAll(official, "26H2", "25H2"), strings.ReplaceAll(official, "Win11", "Win10"),
		strings.ReplaceAll(official, "microsoft.com", "microsoft.com.example.test"), "https://www.microsoft.com/en-us/software-download/windows11",
	} {
		_, err := service.prepareWindowsLink(t.Context(), offer, WindowsSelection{URL: invalid, Language: "Danish"})
		if !errors.Is(err, media.Error{Code: "windows_download_link"}) {
			t.Fatalf("unexpected result for %q: %v", invalid, err)
		}
	}
	_, err = service.prepareWindowsLink(t.Context(), offer, WindowsSelection{URL: official, Language: "Unknown"})
	if !errors.Is(err, media.Error{Code: "windows_download_language"}) {
		t.Fatalf("an unknown language was accepted: %v", err)
	}
}

func TestWindowsServerEvaluationRequiresTheOfficialISOForItsEdition(t *testing.T) {
	const fwlink = "https://go.microsoft.com/fwlink/?linkid=111&culture=en-us"
	const shortLink = "https://aka.ms/WinServ2025iso-enus"
	const official = "https://software-static.download.prss.microsoft.com/sg/2026_SERVER_EVAL_x64FRE_en-us.iso"
	const wrongLocale = "https://software-static.download.prss.microsoft.com/sg/2026_SERVER_EVAL_x64FRE_fr-fr.iso"
	page := `<table><tr><th scope="row">English (United States)</th>
		<td><strong>ISO download</strong><a href="https://go.microsoft.com/fwlink/?linkid=111&amp;culture=en-us">64-bit edition</a></td>
		<td><a href="https://go.microsoft.com/fwlink/?linkid=333">64-bit edition</a></td></tr></table>`
	languages := windowsServerLanguages([]byte(page))
	if len(languages) != 1 || languages[0].ProviderLink != fwlink || languages[0].Locale != "en-us" {
		t.Fatalf("unexpected Microsoft evaluation variants: %+v", languages)
	}
	target := official
	etag := "revision-1"
	service := &Service{client: &http.Client{Transport: fixtureTransport(func(request *http.Request) (*http.Response, error) {
		response := &http.Response{Request: request, Body: http.NoBody, Header: make(http.Header)}
		if request.Method != http.MethodHead {
			return nil, errors.New("the download link lookup may only inspect response headers")
		}
		switch request.URL.String() {
		case fwlink:
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", shortLink)
		case shortLink:
			response.StatusCode = http.StatusFound
			response.Header.Set("Location", target)
		case official, wrongLocale:
			response.StatusCode = http.StatusOK
			response.ContentLength = 4000000000
			response.Header.Set("ETag", etag)
		default:
			t.Errorf("unexpected network target %q", request.URL)
		}
		return response, nil
	})}}
	offer := WindowsOffer{Product: "Windows Server 2025", Version: "2025", Evaluation: true, Languages: languages}
	input := WindowsSelection{URL: fwlink, Language: "English (United States)"}
	original, err := service.prepareWindowsLink(t.Context(), offer, input)
	if err != nil || original.URL != official || original.SHA256 != "" || !strings.HasPrefix(original.Name, "Windows-Server-2025-Evaluation-en-us-") {
		t.Fatalf("unexpected Microsoft evaluation image: %+v, %v", original, err)
	}
	etag = "revision-2"
	updated, err := service.prepareWindowsLink(t.Context(), offer, input)
	if err != nil || updated.Name == original.Name {
		t.Fatalf("a new evaluation image must have a different filename: %+v, %v", updated, err)
	}
	target = wrongLocale
	_, err = service.prepareWindowsLink(t.Context(), offer, input)
	if !errors.Is(err, media.Error{Code: "windows_download_unavailable"}) {
		t.Fatalf("accepted a different evaluation language: %v", err)
	}
	target = "https://downloads.example.test/evaluation.iso"
	_, err = service.prepareWindowsLink(t.Context(), offer, input)
	if !errors.Is(err, media.Error{Code: "windows_download_unavailable"}) {
		t.Fatalf("accepted an evaluation redirect outside Microsoft: %v", err)
	}
}
