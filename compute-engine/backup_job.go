package compute

import "errors"

var ErrBackupJobUnavailable = errors.New("the backup job service is unavailable")
var ErrBackupJobConflict = errors.New("the backup job identifier is already in use")
var ErrBackupSourceChanged = errors.New("the VM or its state changed before or during backup")
