package catalog

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"virtualization-platform/backend/media"
)

const refreshInterval = 6 * time.Hour

type Service struct {
	db          *pgxpool.Pool
	client      *http.Client
	verifier    string
	definitions []definition
}

func New(db *pgxpool.Pool) (*Service, error) {
	definitions, err := sourceDefinitions()
	if err != nil {
		return nil, err
	}
	verifier, _ := exec.LookPath("gpgv")
	return &Service{
		db: db, definitions: definitions, verifier: verifier,
		client: &http.Client{Timeout: 12 * time.Second, CheckRedirect: catalogRedirect},
	}, nil
}

func catalogRedirect(request *http.Request, prior []*http.Request) error {
	if len(prior) == 0 || len(prior) >= 5 || request.URL.Scheme != "https" || request.URL.User != nil || request.URL.Port() != "" {
		return errors.New("invalid catalog redirect")
	}
	original, target := prior[0].URL.Host, request.URL.Host
	if original == target {
		return nil
	}
	if original == "cdimage.debian.org" && (target == "ftp.acc.umu.se" || strings.HasSuffix(target, ".ftp.acc.umu.se") || target == "mirror.accum.se") {
		return nil
	}
	return errors.New("catalog redirect left the approved publisher mirror")
}

type SourceStatus struct {
	ID         string     `json:"id"`
	VerifiedAt *time.Time `json:"verifiedAt,omitempty"`
	Stale      bool       `json:"stale"`
}

type Snapshot struct {
	Sources []SourceStatus `json:"sources"`
	Images  []Image        `json:"images"`
	Windows []WindowsOffer `json:"windows"`
}

func (s *Service) List(ctx context.Context) (Snapshot, error) {
	result := Snapshot{Sources: []SourceStatus{}, Images: []Image{}, Windows: []WindowsOffer{}}
	rows, err := s.db.Query(ctx, "SELECT id,verified_at FROM os_catalog_sources")
	if err != nil {
		return Snapshot{}, err
	}
	timestamps, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (SourceStatus, error) {
		var source SourceStatus
		err := row.Scan(&source.ID, &source.VerifiedAt)
		return source, err
	})
	if err != nil {
		return Snapshot{}, err
	}
	now := time.Now()
	for _, source := range s.definitions {
		status := SourceStatus{ID: source.ID, Stale: true}
		for _, verified := range timestamps {
			if verified.ID == source.ID && verified.VerifiedAt != nil {
				status.VerifiedAt = verified.VerifiedAt
				status.Stale = now.Sub(*verified.VerifiedAt) > 2*refreshInterval
				break
			}
		}
		result.Sources = append(result.Sources, status)
	}
	rows, err = s.db.Query(ctx, "SELECT image FROM os_catalog_images WHERE offered")
	if err != nil {
		return Snapshot{}, err
	}
	images, err := pgx.CollectRows(rows, scanImage)
	if err != nil {
		return Snapshot{}, err
	}
	windows := make(map[string]WindowsOffer)
	for _, image := range images {
		if offer, ok := s.trustedWindows(image); ok {
			windows[image.SourceID] = offer
			continue
		}
		if s.trusted(image) && !catalogDateReached(image.EndOfLife, now) &&
			(image.Family != "fedora" || !catalogDateReached(image.StandardUntil, now)) &&
			(image.Family != "linuxmint" || image.StandardUntil == "" || now.UTC().Format("2006-01") <= image.StandardUntil) {
			image.Signature = nil
			result.Images = append(result.Images, image)
		}
	}
	for _, source := range s.definitions {
		if source.Family == "windows" {
			offer, found := windows[source.ID]
			if !found {
				offer = windowsOffer(source)
			}
			result.Windows = append(result.Windows, offer)
		}
	}
	slices.SortFunc(result.Images, func(a, b Image) int {
		if n := strings.Compare(a.Product, b.Product); n != 0 {
			return n
		}
		if n := compareVersion(b.Version, a.Version); n != 0 {
			return n
		}
		return strings.Compare(a.Filename, b.Filename)
	})
	return result, nil
}

var ErrImageNotFound = errors.New("catalog image was not found")

func (s *Service) Resolve(ctx context.Context, ids []string) (map[string]Image, error) {
	images := make(map[string]Image, len(ids))
	rows, err := s.db.Query(ctx, "SELECT image FROM os_catalog_images WHERE id=ANY($1)", ids)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, scanImage)
	if err != nil {
		return nil, err
	}
	for _, image := range found {
		if s.trusted(image) {
			images[image.ID] = image
		}
	}
	for _, id := range ids {
		if _, ok := images[id]; !ok {
			return nil, ErrImageNotFound
		}
	}
	return images, nil
}

func scanImage(row pgx.CollectableRow) (Image, error) {
	var image Image
	err := row.Scan(&image)
	return image, err
}

func (s *Service) trusted(image Image) bool {
	if image.Windows != nil || image.Family == "windows" || !media.ValidChecksum(image.SHA256) || image.ID != image.catalogID() {
		return false
	}
	for _, source := range s.definitions {
		if source.ID == image.SourceID {
			generated, ok := identify(source, image.Filename)
			if !ok || generated.URL != image.URL || generated.Signer != image.Signer ||
				generated.Version != image.Version || generated.Product != image.Product || generated.SignatureOnHost != image.SignatureOnHost {
				return false
			}
			requiresSHA512 := source.Family == "opensuse" && source.Series != suseTumbleweed
			if (requiresSHA512 && !media.ValidSHA512(image.SHA512)) || (!requiresSHA512 && image.SHA512 != "") {
				return false
			}
			if generated.SignatureOnHost {
				if image.Signature == nil || !image.Signature.Valid() || image.Signature.Fingerprint != generated.Signer {
					return false
				}
			} else if image.Signature != nil {
				return false
			}
			if source.Family == "ubuntu" || source.Family == "debian" {
				return true
			}
			identityMatches := generated.Family == image.Family && generated.Architecture == image.Architecture &&
				generated.Series == image.Series && generated.Format == image.Format && generated.CPUProfile == image.CPUProfile &&
				generated.Rolling == image.Rolling && generated.SupportPage == image.SupportPage
			return identityMatches && validImageLifecycle(source, generated, image)
		}
	}
	return false
}

func validImageLifecycle(source definition, expected, image Image) bool {
	switch source.Family {
	case "linuxmint":
		_, err := time.Parse("2006-01", image.StandardUntil)
		return image.LTS && image.EndOfLife == "" && image.SupportScope == "" &&
			(err == nil || source.Series == "lmde" && image.StandardUntil == "")
	case "alpine":
		_, err := time.Parse(time.DateOnly, image.EndOfLife)
		return !image.LTS && err == nil && image.StandardUntil == image.EndOfLife &&
			(image.SupportScope == "main" || image.SupportScope == "main and community")
	case "freebsd":
		_, err := time.Parse(time.DateOnly, image.EndOfLife)
		return !image.LTS && err == nil && image.StandardUntil == image.EndOfLife && image.SupportScope == ""
	default:
		return expected.StandardUntil == image.StandardUntil && expected.EndOfLife == image.EndOfLife
	}
}

func (s *Service) Run(ctx context.Context, log *slog.Logger) {
	if s.verifier == "" {
		log.Warn("OS catalog refresh requires the gpgv executable")
		return
	}
	timer := time.NewTicker(2 * time.Minute)
	defer timer.Stop()
	for ctx.Err() == nil {
		var group sync.WaitGroup
		for _, source := range s.definitions {
			group.Go(func() {
				if err := s.refresh(ctx, source); err != nil && ctx.Err() == nil {
					log.Warn("could not update OS catalog source", "source", source.ID, "error", err.Error())
				}
			})
		}
		group.Wait()
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
	}
}

func (s *Service) refresh(ctx context.Context, source definition) error {
	ctx, cancel := context.WithTimeout(ctx, 55*time.Second)
	defer cancel()
	var previous time.Time
	err := s.db.QueryRow(ctx, "SELECT verified_at FROM os_catalog_sources WHERE id=$1", source.ID).Scan(&previous)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return err
	}
	started := time.Now()
	if started.Sub(previous) < refreshInterval {
		return nil
	}
	images, err := s.fetch(ctx, source)
	if err != nil {
		return err
	}
	return s.save(ctx, source.ID, started, images)
}

func (s *Service) fetch(ctx context.Context, source definition) ([]Image, error) {
	if source.Family == "windows" {
		return s.fetchWindows(ctx, source)
	}
	var discovered []Image
	var err error
	switch {
	case source.Family == "archlinux":
		discovered, err = s.fetchArch(ctx, source)
	case source.Family == "freebsd":
		discovered, err = s.fetchFreeBSD(ctx, source)
	case source.Family == "linuxmint":
		discovered, err = s.fetchMint(ctx, source)
	case source.Family == "alpine":
		discovered, err = s.fetchAlpine(ctx, source)
	case source.Family == "centos":
		discovered, err = s.fetchCentOS(ctx, source)
	case source.Family == "opensuse":
		discovered, err = s.fetchSUSE(ctx, source)
	case source.Family == "fedora":
		discovered, err = s.fetchFedora(ctx, source)
	case isEnterpriseLinux(source.Family):
		discovered, err = s.fetchEnterprise(ctx, source)
	default:
		discovered, err = s.fetchDebianFamily(ctx, source)
	}
	if err != nil {
		return nil, err
	}
	return s.availableImages(ctx, discovered)
}

func (s *Service) fetchDebianFamily(ctx context.Context, source definition) ([]Image, error) {
	manifest, err := metadata(ctx, s.client, source.Base+"SHA256SUMS")
	if err != nil {
		return nil, err
	}
	signature, err := metadata(ctx, s.client, source.Base+source.Signature)
	if err != nil {
		return nil, err
	}
	if err := verifyManifest(ctx, s.verifier, source, manifest, signature); err != nil {
		return nil, err
	}
	return candidates(source, manifest)
}

func (s *Service) availableImages(ctx context.Context, discovered []Image) ([]Image, error) {
	images := make([]Image, 0, len(discovered))
	for _, image := range discovered {
		request, err := http.NewRequestWithContext(ctx, http.MethodHead, image.URL, nil)
		if err != nil {
			return nil, err
		}
		response, err := s.client.Do(request)
		if err != nil {
			return nil, err
		}
		response.Body.Close()
		switch response.StatusCode {
		case http.StatusForbidden, http.StatusNotFound, http.StatusGone:
			continue
		case http.StatusOK:
			if image.Bytes != 0 && response.ContentLength > 0 && image.Bytes != response.ContentLength {
				return nil, errors.New("published image size differs from the catalog metadata")
			}
			if image.Bytes == 0 {
				image.Bytes = max(0, response.ContentLength)
			}
		default:
			return nil, fmt.Errorf("catalog image metadata returned HTTP %d", response.StatusCode)
		}
		images = append(images, image)
	}
	if len(images) == 0 {
		return nil, errors.New("no installation images are available for this source")
	}
	return images, nil
}

func (s *Service) save(ctx context.Context, source string, verified time.Time, images []Image) error {
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		change, err := tx.Exec(ctx, `INSERT INTO os_catalog_sources (id,verified_at) VALUES ($1,$2)
			ON CONFLICT (id) DO UPDATE SET verified_at=EXCLUDED.verified_at
			WHERE os_catalog_sources.verified_at<EXCLUDED.verified_at`, source, verified)
		if err != nil || change.RowsAffected() == 0 {
			return err
		}
		if _, err := tx.Exec(ctx, "UPDATE os_catalog_images SET offered=false WHERE source_id=$1 AND offered", source); err != nil {
			return err
		}
		batch := &pgx.Batch{}
		for _, image := range images {
			batch.Queue(`INSERT INTO os_catalog_images (id,source_id,image) VALUES ($1,$2,$3)
				ON CONFLICT (id) DO UPDATE SET offered=true,image=EXCLUDED.image`, image.ID, source, image)
		}
		return tx.SendBatch(ctx, batch).Close()
	})
}
