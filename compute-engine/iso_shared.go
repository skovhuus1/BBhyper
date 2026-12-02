package compute

import "time"

const ISOShareTimeout = 15 * time.Minute

type ISOFingerprint struct {
	SharedID string `json:"sharedId"`
	Path     string `json:"path"`
	Bytes    int64  `json:"bytes"`
	SHA256   string `json:"sha256"`
}

func (s ISOFingerprint) Valid() bool {
	return ValidID(s.SharedID) && validISORelativePath(s.Path) && isoExtension(s.Path) &&
		s.Bytes >= 17*2048 && s.Bytes%2048 == 0 && ValidMediaDigest(s.SHA256)
}

type ISOShareRequest struct {
	Source ExternalISO    `json:"source,omitzero"`
	Match  ISOFingerprint `json:"match,omitzero"`
}

func (s ISOShareRequest) Valid() bool {
	if s.Source != (ExternalISO{}) {
		return s.Source.Valid() && s.Match == (ISOFingerprint{})
	}
	return s.Match.Valid()
}

type ISOShareResult struct {
	File        ExternalISO    `json:"file"`
	Fingerprint ISOFingerprint `json:"fingerprint"`
}

func (s ISOShareResult) Valid(request ISOShareRequest) bool {
	if !s.File.Valid() || !s.Fingerprint.Valid() || s.File.Path != s.Fingerprint.Path {
		return false
	}
	if request.Source != (ExternalISO{}) {
		return s.File == request.Source
	}
	return s.Fingerprint == request.Match
}
