// Package redfish inspects a physical system and prepares read-only installer media.
package redfish

import (
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode"
)

const (
	requestTimeout = 12 * time.Second
	attachTimeout  = 2 * time.Minute
	maxDocument    = 256 << 10
)

var (
	systemPath  = regexp.MustCompile(`^/redfish/v1/Systems/[A-Za-z0-9._-]{1,128}$`)
	managerPath = regexp.MustCompile(`^/redfish/v1/Managers/[A-Za-z0-9._-]{1,128}$`)
	segment     = regexp.MustCompile(`^[A-Za-z0-9._-]{1,128}$`)
	hardwareID  = regexp.MustCompile(`^[a-f0-9]{8}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{4}-[a-f0-9]{12}$`)
)

type Client struct {
	origin         *url.URL
	http           *http.Client
	user, password string
}

func (c *Client) CloseIdleConnections() { c.http.CloseIdleConnections() }

type Report struct {
	System            string `json:"system"`
	UUID              string `json:"uuid"`
	PowerState        string `json:"powerState"`
	Manufacturer      string `json:"manufacturer,omitempty"`
	Model             string `json:"model,omitempty"`
	SerialNumber      string `json:"serialNumber,omitempty"`
	Slots             []Slot `json:"slots"`
	RegistrationSlots []Slot `json:"registrationSlots,omitempty"`
	CanSetBootOnce    bool   `json:"canSetBootOnce"`
}

type Slot struct {
	Path           string `json:"path"`
	Inserted       *bool  `json:"inserted,omitempty"`
	WriteProtected *bool  `json:"writeProtected,omitempty"`
	CanInsert      bool   `json:"canInsert"`
}

type Attachment struct {
	System          string `json:"system"`
	UUID            string `json:"uuid"`
	Slot            string `json:"slot"`
	Image           string `json:"image"`
	AlreadyAttached bool   `json:"alreadyAttached"`
}

type reference struct {
	Path string `json:"@odata.id"`
}

type computer struct {
	reference
	UUID, SystemType, PowerState      string
	Manufacturer, Model, SerialNumber string
	VirtualMedia                      reference
	Links                             struct{ ManagedBy []reference }
	ETag                              string `json:"@odata.etag"`
	Boot                              bootOverride
	Actions                           map[string]resetAction
}

type manager struct {
	reference
	VirtualMedia reference
	Links        struct{ ManagerForServers []reference }
}

type mediaSlot struct {
	reference
	MediaTypes     []string
	Image          string
	Inserted       *bool
	WriteProtected *bool
	Actions        map[string]struct {
		Target string `json:"target"`
	}
}

func New(origin, user, password string, trustPEM []byte) (*Client, error) {
	base, err := httpsURL(origin)
	if err != nil || (base.Path != "" && base.Path != "/") {
		return nil, errors.New("provide a Redfish HTTPS origin without a resource path")
	}
	if user == "" || password == "" || strings.Contains(user, ":") ||
		strings.ContainsFunc(user, unicode.IsControl) || strings.ContainsFunc(password, unicode.IsControl) {
		return nil, errors.New("invalid Redfish credentials")
	}
	roots := x509.NewCertPool()
	if !roots.AppendCertsFromPEM(trustPEM) {
		return nil, errors.New("provide a Redfish trust certificate in PEM format")
	}
	return &Client{
		origin: base, user: user, password: password, http: httpsClient(roots),
	}, nil
}

func httpsURL(raw string) (*url.URL, error) {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "https" || parsed.Hostname() == "" || parsed.Opaque != "" ||
		parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") {
		return nil, errors.New("provide an HTTPS URL without credentials, query, or fragment")
	}
	return parsed, nil
}

func httpsClient(roots *x509.CertPool) *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots},
			DisableCompression:    true,
			ResponseHeaderTimeout: requestTimeout,
			TLSHandshakeTimeout:   requestTimeout,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

func (c *Client) Inspect(ctx context.Context, system, expectedUUID string) (Report, error) {
	host, slots, err := c.inspect(ctx, system, expectedUUID)
	if err != nil {
		return Report{}, err
	}
	_, bootErr := host.opticalBoot()
	report := Report{System: host.Path, UUID: host.UUID, PowerState: host.PowerState, Slots: make([]Slot, 0, len(slots)),
		Manufacturer: host.Manufacturer, Model: host.Model, SerialNumber: host.SerialNumber, CanSetBootOnce: bootErr == nil}
	for _, slot := range slots {
		observed := Slot{Path: slot.Path, Inserted: slot.Inserted,
			WriteProtected: slot.WriteProtected, CanInsert: slot.insertTarget() != ""}
		if slot.optical() {
			report.Slots = append(report.Slots, observed)
		} else if slot.registrationUSB() && slot.empty() && observed.CanInsert {
			report.RegistrationSlots = append(report.RegistrationSlots, observed)
		}
	}
	return report, nil
}

// PowerState reads only the physical system bound to the approved UUID.
func (c *Client) PowerState(ctx context.Context, system, uuid string) (string, error) {
	uuid = strings.ToLower(uuid)
	if !validSystemIdentity(system, uuid) {
		return "", errors.New("provide a Redfish System path and physical system UUID")
	}
	host, err := c.readSystem(ctx, system, uuid)
	if err != nil {
		return "", err
	}
	switch host.PowerState {
	case "On", "Off", "PoweringOn", "PoweringOff", "Paused":
		return host.PowerState, nil
	}
	return "", errors.New("unrecognized Redfish power state")
}

func ValidateInstallerTarget(system, uuid, slot string) error {
	const virtualMedia = "/VirtualMedia/"
	parent, name, found := strings.Cut(slot, virtualMedia)
	if !validSystemIdentity(system, uuid) || !found || !segment.MatchString(name) || name == "." || name == ".." ||
		(parent != system && !validResourcePath(managerPath, parent)) {
		return errors.New("provide a Redfish System path, physical UUID and optical slot")
	}
	return nil
}

func (c *Client) Attach(ctx context.Context, system, expectedUUID, slotPath string, image VerifiedISO) (Attachment, error) {
	if image.url == "" {
		return Attachment{}, errors.New("verify the signed installer ISO before attaching it")
	}
	host, slots, err := c.inspect(ctx, system, expectedUUID)
	if err != nil {
		return Attachment{}, err
	}
	if host.PowerState != "Off" {
		return Attachment{}, errors.New("the selected Redfish system must be powered off")
	}
	var selected []mediaSlot
	for _, slot := range slots {
		if slot.optical() && ((slotPath == "" && slot.insertTarget() != "") || slot.Path == slotPath) {
			selected = append(selected, slot)
		}
	}
	if len(selected) != 1 {
		return Attachment{}, errors.New("select exactly one optical Redfish slot")
	}
	slot := selected[0]
	result := Attachment{System: host.Path, UUID: host.UUID, Slot: slot.Path, Image: image.url}
	if slot.attached(image.url) {
		result.AlreadyAttached = true
		return result, nil
	}
	if !slot.empty() || slot.insertTarget() == "" {
		return Attachment{}, errors.New("the selected optical slot must be confirmed empty and support InsertMedia")
	}
	err = c.insertReadOnly(ctx, host, slot, insertMedia{Image: image.url})
	return result, err
}

type insertMedia struct {
	Image                string
	Inserted             bool
	WriteProtected       bool
	TransferProtocolType string `json:",omitempty"`
	UserName             string `json:",omitempty"`
	Password             string `json:",omitempty"`
}

func (c *Client) insertReadOnly(ctx context.Context, host computer, slot mediaSlot, media insertMedia) error {
	host, err := c.readSystem(ctx, host.Path, host.UUID)
	if err != nil {
		return err
	}
	if host.PowerState != "Off" {
		return errors.New("the selected Redfish system changed power state")
	}
	current, err := c.readSlot(ctx, slot.Path)
	if err != nil {
		return err
	}
	if current.optical() != slot.optical() || current.registrationUSB() != slot.registrationUSB() {
		return errors.New("the selected Redfish media type changed")
	}
	if current.attached(media.Image) {
		return nil
	}
	if !current.empty() || current.insertTarget() == "" {
		return errors.New("the selected Redfish slot is no longer available")
	}
	media.Inserted, media.WriteProtected = true, true
	body, err := json.Marshal(media)
	if err != nil {
		return err
	}
	defer clear(body)
	if err := c.request(ctx, http.MethodPost, current.insertTarget(), body, nil); err != nil {
		return fmt.Errorf("InsertMedia not confirmed; inspect the slot before retrying: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, attachTimeout)
	defer cancel()
	for {
		current, err := c.readSlot(ctx, slot.Path)
		if err != nil {
			return fmt.Errorf("could not confirm read-only media after InsertMedia: %w", err)
		}
		if current.attached(media.Image) {
			return nil
		}
		if current.Image != "" && current.Image != media.Image ||
			current.Inserted != nil && *current.Inserted && current.WriteProtected != nil && !*current.WriteProtected {
			return errors.New("the slot reported other media or writable media after InsertMedia")
		}
		select {
		case <-ctx.Done():
			return errors.New("read-only media is unconfirmed; inspect the slot before retrying")
		case <-time.After(time.Second):
		}
	}
}

func (s mediaSlot) insertTarget() string {
	want := s.Path + "/Actions/VirtualMedia.InsertMedia"
	if s.Actions["#VirtualMedia.InsertMedia"].Target == want {
		return want
	}
	return ""
}

func (s mediaSlot) attached(image string) bool {
	return s.Image == image && s.Inserted != nil && *s.Inserted && s.WriteProtected != nil && *s.WriteProtected
}

func (s mediaSlot) optical() bool {
	return slices.Contains(s.MediaTypes, "CD") || slices.Contains(s.MediaTypes, "DVD")
}

func (s mediaSlot) registrationUSB() bool {
	return !s.optical() && slices.Contains(s.MediaTypes, "USBStick")
}

func (s mediaSlot) empty() bool {
	return s.Inserted != nil && !*s.Inserted && s.Image == ""
}

func (c *Client) inspect(ctx context.Context, path, expectedUUID string) (computer, []mediaSlot, error) {
	expectedUUID = strings.ToLower(expectedUUID)
	if !validSystemIdentity(path, expectedUUID) {
		return computer{}, nil, errors.New("provide a Redfish System path and physical system UUID")
	}
	host, err := c.readSystem(ctx, path, expectedUUID)
	if err != nil {
		return computer{}, nil, err
	}
	collections, err := c.collections(ctx, host)
	if err != nil {
		return computer{}, nil, err
	}
	var result []mediaSlot
	for _, path := range collections {
		slots, err := c.mediaSlots(ctx, path)
		if err != nil {
			return computer{}, nil, err
		}
		result = append(result, slots...)
	}
	return host, result, nil
}

func validSystemIdentity(path, uuid string) bool {
	return validResourcePath(systemPath, path) && hardwareID.MatchString(uuid) &&
		uuid != "00000000-0000-0000-0000-000000000000" && uuid != "ffffffff-ffff-ffff-ffff-ffffffffffff"
}

func (c *Client) readSystem(ctx context.Context, path, expectedUUID string) (computer, error) {
	var host computer
	tag, err := c.exchange(ctx, http.MethodGet, path, nil, "", &host)
	if err != nil {
		return computer{}, err
	}
	if tag != "" {
		host.ETag = tag
	}
	host.UUID = strings.ToLower(host.UUID)
	if host.Path != path || host.UUID != expectedUUID || host.SystemType != "Physical" {
		return computer{}, errors.New("Redfish physical system identity does not match")
	}
	return host, nil
}

func validResourcePath(pattern *regexp.Regexp, path string) bool {
	_, tail, _ := strings.Cut(path, "/v1/")
	_, id, _ := strings.Cut(tail, "/")
	return pattern.MatchString(path) && id != "." && id != ".."
}

func (c *Client) collections(ctx context.Context, host computer) ([]string, error) {
	if path := host.VirtualMedia.Path; path != "" {
		if path != host.Path+"/VirtualMedia" {
			return nil, errors.New("unexpected system VirtualMedia path")
		}
		return []string{path}, nil
	}
	var paths []string
	if len(host.Links.ManagedBy) > 8 {
		return nil, errors.New("too many Redfish managers for this system")
	}
	for _, link := range host.Links.ManagedBy {
		var managed manager
		if !validResourcePath(managerPath, link.Path) {
			return nil, errors.New("invalid Redfish manager reference")
		}
		if err := c.request(ctx, http.MethodGet, link.Path, nil, &managed); err != nil {
			return nil, err
		}
		if managed.Path != link.Path {
			return nil, errors.New("Redfish manager identity does not match")
		}
		if managed.VirtualMedia.Path == "" || len(managed.Links.ManagerForServers) != 1 ||
			managed.Links.ManagerForServers[0].Path != host.Path {
			continue
		}
		if managed.VirtualMedia.Path != managed.Path+"/VirtualMedia" || slices.Contains(paths, managed.VirtualMedia.Path) {
			return nil, errors.New("invalid Redfish manager VirtualMedia path")
		}
		paths = append(paths, managed.VirtualMedia.Path)
	}
	return paths, nil
}

func (c *Client) mediaSlots(ctx context.Context, path string) ([]mediaSlot, error) {
	var list struct {
		reference
		Members []reference
		Next    string `json:"Members@odata.nextLink"`
	}
	if err := c.request(ctx, http.MethodGet, path, nil, &list); err != nil {
		return nil, err
	}
	if list.Path != path || list.Next != "" || len(list.Members) > 16 {
		return nil, errors.New("unsupported Redfish VirtualMedia collection")
	}
	seen := make(map[string]bool)
	var result []mediaSlot
	for _, link := range list.Members {
		name, found := strings.CutPrefix(link.Path, path+"/")
		if !found || !segment.MatchString(name) || name == "." || name == ".." || seen[link.Path] {
			return nil, errors.New("invalid Redfish VirtualMedia member")
		}
		seen[link.Path] = true
		slot, err := c.readSlot(ctx, link.Path)
		if err != nil {
			return nil, err
		}
		result = append(result, slot)
	}
	return result, nil
}

func (c *Client) readSlot(ctx context.Context, path string) (mediaSlot, error) {
	var slot mediaSlot
	if err := c.request(ctx, http.MethodGet, path, nil, &slot); err != nil {
		return mediaSlot{}, err
	}
	if slot.Path != path {
		return mediaSlot{}, errors.New("Redfish media slot identity does not match")
	}
	return slot, nil
}

func (c *Client) request(ctx context.Context, method, path string, body []byte, output any) error {
	_, err := c.exchange(ctx, method, path, body, "", output)
	return err
}

func (c *Client) exchange(ctx context.Context, method, path string, body []byte, condition string, output any) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()
	target := *c.origin
	target.Path, target.RawPath = path, ""
	req, err := http.NewRequestWithContext(ctx, method, target.String(), bytes.NewReader(body))
	if err != nil {
		return "", errors.New("could not construct Redfish request")
	}
	req.SetBasicAuth(c.user, c.password)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if condition != "" {
		req.Header.Set("If-Match", condition)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return "", fmt.Errorf("Redfish %s connection failed", method)
	}
	defer resp.Body.Close()
	if output == nil && (resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent) {
		return "", nil
	}
	if output == nil || resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("Redfish %s returned HTTP %d", method, resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxDocument+1))
	if err != nil || len(data) > maxDocument || json.Unmarshal(data, output) != nil {
		return "", errors.New("invalid Redfish document")
	}
	return resp.Header.Get("ETag"), nil
}
