package backup

import "errors"

var ErrRepositoryCapacity = errors.New("the backup repository exceeded its configured capacity")

const maximumRepositoryCapacity = 1 << 60
