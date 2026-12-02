package compute

import "errors"

var ErrBackupJobUnavailable = errors.New("the backup job service is unavailable")
var ErrBackupJobConflict = errors.New("the backup job identifier is already in use")
