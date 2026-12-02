package catalog

import (
	"bufio"
	"bytes"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"virtualization-platform/backend/media"
)

var (
	bsdSHA256 = regexp.MustCompile(`^SHA256 \((\S+)\) = (\S+)$`)
	bsdSize   = regexp.MustCompile(`^# (\S+): ([0-9]+) bytes$`)
)

type isoChecksum struct {
	digest string
	bytes  int64
}

// readBSDChecksums parses the already verified manifest for this source.
func readBSDChecksums(plaintext []byte, accept func(string) bool) (map[string]isoChecksum, error) {
	files := make(map[string]isoChecksum)
	scanner := bufio.NewScanner(bytes.NewReader(plaintext))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if match := bsdSHA256.FindStringSubmatch(line); match != nil && accept(match[1]) {
			data := files[match[1]]
			digest := strings.ToLower(match[2])
			if !media.ValidChecksum(digest) || data.digest != "" && data.digest != digest {
				return nil, errors.New("invalid or conflicting signed ISO checksum")
			}
			data.digest = digest
			files[match[1]] = data
		}
		if match := bsdSize.FindStringSubmatch(line); match != nil && accept(match[1]) {
			data := files[match[1]]
			size, err := strconv.ParseInt(match[2], 10, 64)
			if err != nil || size < 17*2048 || size%2048 != 0 || data.bytes != 0 && data.bytes != size {
				return nil, errors.New("invalid or conflicting signed ISO size")
			}
			data.bytes = size
			files[match[1]] = data
		}
	}
	return files, scanner.Err()
}
