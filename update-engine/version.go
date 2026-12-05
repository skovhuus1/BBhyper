package update

import (
	"cmp"
	"errors"
	"strings"
)

type semanticVersion struct {
	core       [3]string
	prerelease []string
}

func parseVersion(value string) (semanticVersion, error) {
	match := version.FindStringSubmatch(value)
	if match == nil {
		return semanticVersion{}, errors.New("expected a SemVer version")
	}
	result := semanticVersion{core: [3]string{match[1], match[2], match[3]}}
	if match[4] != "" {
		result.prerelease = strings.Split(match[4][1:], ".")
	}
	for _, identifier := range result.prerelease {
		if len(identifier) > 1 && identifier[0] == '0' && numericIdentifier(identifier) {
			return semanticVersion{}, errors.New("SemVer numeric prerelease identifiers cannot have leading zeros")
		}
	}
	return result, nil
}

func compareVersions(a, b semanticVersion) int {
	for i := range a.core {
		if result := compareNumericIdentifiers(a.core[i], b.core[i]); result != 0 {
			return result
		}
	}
	if len(a.prerelease) == 0 || len(b.prerelease) == 0 {
		return cmp.Compare(len(b.prerelease), len(a.prerelease))
	}
	for i := range min(len(a.prerelease), len(b.prerelease)) {
		left, right := a.prerelease[i], b.prerelease[i]
		isLeftNumeric, isRightNumeric := numericIdentifier(left), numericIdentifier(right)
		switch {
		case isLeftNumeric && isRightNumeric:
			if result := compareNumericIdentifiers(left, right); result != 0 {
				return result
			}
		case isLeftNumeric:
			return -1
		case isRightNumeric:
			return 1
		default:
			if result := strings.Compare(left, right); result != 0 {
				return result
			}
		}
	}
	return cmp.Compare(len(a.prerelease), len(b.prerelease))
}

func numericIdentifier(value string) bool {
	return strings.Trim(value, "0123456789") == ""
}

func compareNumericIdentifiers(a, b string) int {
	return cmp.Or(cmp.Compare(len(a), len(b)), strings.Compare(a, b))
}

type Policy struct {
	InstalledVersion string
	Channel          string
}

func ValidVersion(value string) bool {
	_, err := parseVersion(value)
	return err == nil
}

func VersionAtLeast(value, minimum string) bool {
	actual, err := parseVersion(value)
	required, minimumErr := parseVersion(minimum)
	return err == nil && minimumErr == nil && compareVersions(actual, required) >= 0
}

func ValidChannel(channel string) bool {
	return channel == "stable" || channel == "beta" || channel == "development"
}

func ValidID(id string) bool { return digest.MatchString(id) }

func (p Policy) configuredChannel() string {
	channel := p.Channel
	if channel == "" {
		channel = "stable"
	}
	return channel
}

func (p Policy) check(manifest Manifest) error {
	if manifest.Channel != p.configuredChannel() {
		return errors.New("release is outside the configured update channel")
	}
	current, err := parseVersion(p.InstalledVersion)
	if err != nil {
		return errors.New("installed BBHyper version is missing or invalid")
	}
	next, err := parseVersion(manifest.Version)
	if err != nil {
		return err
	}
	if compareVersions(next, current) <= 0 {
		return errors.New("release must be newer than the installed BBHyper version")
	}
	return nil
}
