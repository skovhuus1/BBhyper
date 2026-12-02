package catalog

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"virtualization-platform/backend/media"
)

const windows11Lifecycle = "https://learn.microsoft.com/en-us/windows/release-health/windows11-release-information"

var windowsSources = map[string]struct {
	product   string
	page      string
	support   string
	resources Resources
}{
	"10":          {"Windows 10", "https://www.microsoft.com/en-us/software-download/windows10ISO", "https://learn.microsoft.com/en-us/lifecycle/products/windows-10-home-and-pro", Resources{2, 4096, 48}},
	"11":          {"Windows 11", "https://www.microsoft.com/en-us/software-download/windows11", windows11Lifecycle, Resources{2, 4096, 64}},
	"server-2022": {"Windows Server 2022", "https://www.microsoft.com/en-us/evalcenter/download-windows-server-2022", "https://learn.microsoft.com/en-us/lifecycle/products/windows-server-2022", Resources{2, 4096, 64}},
	"server-2025": {"Windows Server 2025", "https://www.microsoft.com/en-us/evalcenter/download-windows-server-2025", "https://learn.microsoft.com/en-us/lifecycle/products/windows-server-2025", Resources{2, 4096, 64}},
}

type WindowsLanguage struct {
	Name         string `json:"name"`
	SHA256       string `json:"sha256,omitempty"`
	ProviderLink string `json:"providerLink,omitempty"`
	Locale       string `json:"locale,omitempty"`
}

type WindowsOffer struct {
	ID           string            `json:"id"`
	Product      string            `json:"product"`
	Version      string            `json:"version,omitempty"`
	DownloadPage string            `json:"downloadPage"`
	SupportPage  string            `json:"supportPage"`
	SupportUntil string            `json:"supportUntil,omitempty"`
	EndOfLife    string            `json:"endOfLife,omitempty"`
	Evaluation   bool              `json:"evaluation,omitempty"`
	RequiresTPM  bool              `json:"requiresTpm,omitempty"`
	Resources    Resources         `json:"resources"`
	Languages    []WindowsLanguage `json:"languages"`
}

type WindowsSelection struct {
	OfferID  string `json:"offerId"`
	Language string `json:"language"`
	URL      string `json:"url"`
}

var (
	windowsFeatureVersion = regexp.MustCompile(`\bVersion\s+([0-9]{2}H[12])\b`)
	windowsTableCell      = regexp.MustCompile(`(?is)<t[dh]\b[^>]*>(.*?)</t[dh]>`)
	windowsISOAnchor      = regexp.MustCompile(`(?is)<a\b[^>]*\bhref\s*=\s*"([^"]+)"[^>]*>\s*64-bit edition\s*</a>`)
	windowsServerName     = regexp.MustCompile(`(?i)^(?:[a-z0-9._-]+_)?SERVER_EVAL_x64FRE_([a-z]{2}-[a-z]{2})\.iso$`)
	windowsClientName     = regexp.MustCompile(`(?i)^win(?:dows)?(10|11)_([0-9]{2}H[12])(?:v[0-9]+)?_[a-z0-9_-]+_x64(?:v[0-9]+)?\.iso$`)
	windowsServerShortURL = regexp.MustCompile(`(?i)^/winserv[0-9]{4}iso-[a-z0-9-]+$`)
)

func validateWindowsSource(source definition) error {
	product, ok := windowsSources[source.Series]
	if !ok || source.ID != "windows-"+source.Series || source.Index != product.page ||
		source.SupportPage != product.support || source.Base != "" || source.Signature != "" || source.Fingerprint != "" ||
		source.LTS || source.RepositoryArch != "" || len(source.Releases) != 0 {
		return fmt.Errorf("invalid Microsoft Windows catalog definition %q", source.ID)
	}
	for _, date := range []string{source.StandardUntil, source.EndOfLife} {
		if date != "" {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				return err
			}
		}
	}
	return nil
}

func windowsOffer(source definition) WindowsOffer {
	product := windowsSources[source.Series]
	evaluation := strings.HasPrefix(source.Series, "server-")
	page := product.page
	if evaluation {
		page = strings.Replace(page, "/download-windows-server-", "/evaluate-windows-server-", 1)
	}
	return WindowsOffer{
		Product: product.product, DownloadPage: page, SupportPage: product.support, Resources: product.resources,
		SupportUntil: source.StandardUntil, EndOfLife: source.EndOfLife,
		Evaluation: evaluation, RequiresTPM: source.Series == "11",
		Languages: []WindowsLanguage{},
	}
}

func (o WindowsOffer) identity(sourceID string) string {
	o.ID = ""
	body, _ := json.Marshal(o)
	return fmt.Sprintf("%x", sha256.Sum256(append([]byte(sourceID+"\n"), body...)))
}

func (s *Service) fetchWindows(ctx context.Context, source definition) ([]Image, error) {
	raw, err := metadata(ctx, s.client, source.Index)
	if err != nil {
		return nil, err
	}
	offer := windowsOffer(source)
	if offer.Evaluation {
		offer.Version = strings.TrimPrefix(source.Series, "server-")
		offer.Languages = windowsServerLanguages(raw)
	} else {
		match := windowsFeatureVersion.FindSubmatch(raw)
		if match == nil {
			return nil, errors.New("Microsoft ISO version was not found")
		}
		offer.Version = string(match[1])
		offer.Languages = windowsClientLanguages(raw)
		if source.Series == "11" {
			support, err := metadata(ctx, s.client, source.SupportPage)
			if err != nil {
				return nil, err
			}
			offer.EndOfLife = windows11Support(support, offer.Version)
		}
	}
	if len(offer.Languages) == 0 || len(offer.Languages) > 80 {
		return nil, errors.New("Microsoft did not publish an expected ISO language table")
	}
	offer.ID = offer.identity(source.ID)
	return []Image{{ID: offer.ID, SourceID: source.ID, Family: "windows", Windows: &offer}}, nil
}

func windowsClientLanguages(raw []byte) []WindowsLanguage {
	seen := make(map[string]string)
	for _, row := range publisherRows(raw) {
		if len(row) != 2 {
			continue
		}
		lang, ok := strings.CutSuffix(row[0], " 64-bit")
		digest := strings.ToLower(row[1])
		if !ok || lang == "" || !media.ValidChecksum(digest) {
			continue
		}
		if earlier, exists := seen[lang]; exists && earlier != digest {
			return nil
		}
		seen[lang] = digest
	}
	out := make([]WindowsLanguage, 0, len(seen))
	for label, digest := range seen {
		out = append(out, WindowsLanguage{Name: label, SHA256: digest})
	}
	slices.SortFunc(out, func(a, b WindowsLanguage) int { return strings.Compare(a.Name, b.Name) })
	return out
}

var serverLocales = map[string]string{
	"English (United States)": "en-us", "Chinese (Simplified)": "zh-cn", "French": "fr-fr", "German": "de-de",
	"Italian": "it-it", "Japanese": "ja-jp", "Russian": "ru-ru", "Spanish": "es-es",
}

func windowsServerLanguages(raw []byte) []WindowsLanguage {
	var out []WindowsLanguage
	seen := make(map[string]bool)
	for _, match := range publisherRow.FindAllSubmatch(raw, -1) {
		cells := windowsTableCell.FindAllSubmatch(match[1], -1)
		if len(cells) < 2 {
			continue
		}
		label := strings.TrimSpace(html.UnescapeString(publisherTag.ReplaceAllString(string(cells[0][1]), " ")))
		locale := serverLocales[label]
		if locale == "" || seen[label] || !strings.Contains(string(cells[1][1]), "ISO download") {
			continue
		}
		link := windowsISOAnchor.FindSubmatch(cells[1][1])
		if link == nil {
			continue
		}
		rawLink := html.UnescapeString(string(link[1]))
		if !microsoftForwardDownload(rawLink) {
			continue
		}
		out = append(out, WindowsLanguage{Name: label, ProviderLink: rawLink, Locale: locale})
		seen[label] = true
	}
	slices.SortFunc(out, func(a, b WindowsLanguage) int { return strings.Compare(a.Name, b.Name) })
	return out
}

func microsoftForwardDownload(raw string) bool {
	parsed, err := url.Parse(raw)
	return err == nil && parsed.Scheme == "https" && parsed.Host == "go.microsoft.com" && parsed.User == nil &&
		(parsed.Path == "/fwlink/" || parsed.Path == "/fwlink/p/") && parsed.Fragment == "" && len(raw) <= 4096
}

func windows11Support(raw []byte, version string) string {
	for _, row := range publisherRows(raw) {
		if len(row) >= 5 && row[0] == version && row[1] == "General Availability Channel" {
			if _, err := time.Parse(time.DateOnly, row[3]); err == nil {
				return row[3]
			}
		}
	}
	return ""
}

func microsoftISO(raw string) (*url.URL, bool) {
	parsed, err := url.Parse(raw)
	if err != nil || len(raw) > 4096 || parsed.Scheme != "https" || parsed.User != nil || parsed.Fragment != "" || parsed.Opaque != "" {
		return nil, false
	}
	if !media.IsMicrosoftDownloadHost(parsed.Host) {
		return nil, false
	}
	return parsed, true
}

func (s *Service) windowsServerDownload(ctx context.Context, variant WindowsLanguage, pasted string) (string, string, error) {
	official := variant.ProviderLink
	if !microsoftForwardDownload(official) {
		return "", "", media.Error{Code: "windows_download_unavailable"}
	}
	if pasted != official {
		if candidate, ok := microsoftISO(pasted); !ok || candidate.RawQuery != "" {
			return "", "", media.Error{Code: "windows_download_link"}
		}
	}
	// Resolve the exact Microsoft-published link before trusting any evaluation ISO URL.
	client := *s.client
	client.CheckRedirect = func(req *http.Request, prior []*http.Request) error {
		_, cdn := microsoftISO(req.URL.String())
		shortLink := req.URL.Host == "aka.ms" && req.URL.Scheme == "https" && req.URL.User == nil &&
			req.URL.Fragment == "" && req.URL.RawQuery == "" && windowsServerShortURL.MatchString(req.URL.Path)
		if (!cdn && !shortLink) || len(prior) >= 5 {
			return errors.New("Microsoft evaluation redirect did not lead to an approved download")
		}
		return nil
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodHead, official, nil)
	if err != nil {
		return "", "", media.Error{Code: "windows_download_link"}
	}
	response, err := client.Do(request)
	if err != nil {
		return "", "", media.Error{Code: "windows_download_unavailable"}
	}
	defer response.Body.Close()
	direct := response.Request.URL.String()
	match := windowsServerName.FindStringSubmatch(path.Base(response.Request.URL.Path))
	if _, ok := microsoftISO(direct); !ok || response.StatusCode != http.StatusOK || len(match) == 0 ||
		!strings.EqualFold(match[1], variant.Locale) || response.ContentLength <= 0 {
		return "", "", media.Error{Code: "windows_download_unavailable"}
	}
	if pasted != official && pasted != direct {
		return "", "", media.Error{Code: "windows_download_link"}
	}
	metadataID := fmt.Sprintf("%s\n%s\n%s\n%d", direct, response.Header.Get("ETag"), response.Header.Get("Last-Modified"), response.ContentLength)
	digest := sha256.Sum256([]byte(metadataID))
	return direct, fmt.Sprintf("%x", digest[:8]), nil
}

func (s *Service) PrepareWindows(ctx context.Context, input WindowsSelection) (WindowsOffer, media.Request, error) {
	if !media.ValidChecksum(input.OfferID) {
		return WindowsOffer{}, media.Request{}, media.Error{Code: "windows_download_link"}
	}
	var image Image
	err := s.db.QueryRow(ctx, "SELECT image FROM os_catalog_images WHERE id=$1", input.OfferID).Scan(&image)
	if errors.Is(err, pgx.ErrNoRows) {
		return WindowsOffer{}, media.Request{}, ErrImageNotFound
	}
	if err != nil {
		return WindowsOffer{}, media.Request{}, err
	}
	offer, ok := s.trustedWindows(image)
	if !ok {
		return WindowsOffer{}, media.Request{}, ErrImageNotFound
	}
	request, err := s.prepareWindowsLink(ctx, offer, input)
	return offer, request, err
}

func (s *Service) prepareWindowsLink(ctx context.Context, offer WindowsOffer, input WindowsSelection) (media.Request, error) {
	variant := slices.IndexFunc(offer.Languages, func(v WindowsLanguage) bool { return v.Name == input.Language })
	if variant < 0 {
		return media.Request{}, media.Error{Code: "windows_download_language"}
	}
	selected := offer.Languages[variant]
	address := strings.TrimSpace(input.URL)
	var revision string
	var err error
	if offer.Evaluation {
		address, revision, err = s.windowsServerDownload(ctx, selected, address)
		if err != nil {
			return media.Request{}, err
		}
	} else {
		parsed, ok := microsoftISO(address)
		if !ok {
			return media.Request{}, media.Error{Code: "windows_download_link"}
		}
		match := windowsClientName.FindStringSubmatch(path.Base(parsed.Path))
		if len(match) == 0 || !strings.HasPrefix(offer.Product, "Windows "+match[1]) || !strings.EqualFold(match[2], offer.Version) {
			return media.Request{}, media.Error{Code: "windows_download_link"}
		}
	}
	parsed, _ := microsoftISO(address)
	name := path.Base(parsed.Path)
	if offer.Evaluation {
		name = "Windows-Server-" + offer.Version + "-Evaluation-" + selected.Locale + "-" + revision + ".iso"
	}
	return (media.Request{URL: address, Name: name, SHA256: selected.SHA256}).Normalize()
}

func (s *Service) trustedWindows(image Image) (WindowsOffer, bool) {
	if image.Family != "windows" || image.Windows == nil || image.Windows.ID != image.ID || image.Windows.identity(image.SourceID) != image.ID {
		return WindowsOffer{}, false
	}
	for _, source := range s.definitions {
		if source.ID == image.SourceID && source.Family == "windows" {
			baseline := windowsOffer(source)
			offer := *image.Windows
			return offer, offer.Product == baseline.Product && offer.Resources == baseline.Resources &&
				offer.DownloadPage == baseline.DownloadPage && offer.SupportPage == baseline.SupportPage &&
				offer.Evaluation == baseline.Evaluation && offer.RequiresTPM == baseline.RequiresTPM
		}
	}
	return WindowsOffer{}, false
}
