package auth

import (
	"encoding/json"
	"errors"
	"regexp"
)

var usernamePattern = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,31}$`)

type InstallerAccount struct {
	Username     string `json:"username"`
	PasswordHash string `json:"passwordHash"`
}

func NewInstallerAccount(username, password string) (InstallerAccount, error) {
	if !usernamePattern.MatchString(username) {
		return InstallerAccount{}, ErrInput
	}
	hash, err := hashPassword(password)
	if err != nil {
		return InstallerAccount{}, err
	}
	return InstallerAccount{Username: username, PasswordHash: hash}, nil
}

func ParseInstallerAccount(record string) (*InstallerAccount, error) {
	if record == "" {
		return nil, nil
	}
	var account InstallerAccount
	if err := json.Unmarshal([]byte(record), &account); err != nil || !usernamePattern.MatchString(account.Username) {
		return nil, errors.New("invalid installer account")
	}
	if _, _, valid := passwordDigest(account.PasswordHash); !valid {
		return nil, errors.New("invalid installer password hash")
	}
	return &account, nil
}
