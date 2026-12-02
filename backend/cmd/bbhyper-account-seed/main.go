package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"

	"virtualization-platform/backend/auth"
)

func main() {
	if err := writeAccount(os.Stdin, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func writeAccount(input io.Reader, output io.Writer) error {
	const maxInput = 1024
	data, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(data) > maxInput {
		return errors.New("cannot read the installer account")
	}
	defer clear(data)
	username, password, ok := bytes.Cut(data, []byte{'\n'})
	if !ok {
		return errors.New("the installer account requires a username and password")
	}
	account, err := auth.NewInstallerAccount(string(username), string(password))
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(account)
}
