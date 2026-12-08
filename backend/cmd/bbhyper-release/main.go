package main

import (
	"crypto/ed25519"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"virtualization-platform/backend/nodejoin"
	"virtualization-platform/update-engine"
)

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: bbhyper-release <manifest|sign|verify|stage|receive-bootstrap|install-bootstrap|activate-bootstrap|dependencies-manifest|sign-dependencies|install-dependencies|receive-dependencies|plan-node|prepare-node|install-node|recover-node|schedule-node|scheduled-node|cancel-scheduled-node|check|fetch|split-iso|assemble-iso|fetch-iso|inspect-bmc|stage-bmc-media>")
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	switch args[0] {
	case "manifest":
		dir := flags.String("directory", ".", "Directory holding the release artifacts")
		version := flags.String("version", "", "Semantic version")
		channel := flags.String("channel", "development", "Release channel")
		commit := flags.String("commit", "", "Git commit")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		root, err := os.OpenRoot(*dir)
		if err != nil {
			return err
		}
		defer root.Close()
		manifest, err := update.CreateManifest(root, *version, *channel, *commit)
		if err != nil {
			return err
		}
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(manifest)
	case "sign", "sign-dependencies":
		name := update.ManifestFile
		if args[0] == "sign-dependencies" {
			name = update.DependenciesManifestFile
		}
		manifest := flags.String("manifest", name, "Manifest file")
		key := flags.String("private-key", "", "Ed25519 PKCS#8 private key")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		var payload []byte
		var err error
		if args[0] == "sign-dependencies" {
			payload, err = boundedFile(*manifest, 2<<20)
			if err == nil {
				_, err = update.ParseDependenciesManifest(payload)
			}
		} else {
			payload, err = smallFile(*manifest)
			if err == nil {
				_, err = update.Parse(payload)
			}
		}
		if err != nil {
			return err
		}
		der, err := keyBytes(*key, "PRIVATE KEY")
		if err != nil {
			return err
		}
		defer clear(der)
		rawKey, err := x509.ParsePKCS8PrivateKey(der)
		privateKey, ok := rawKey.(ed25519.PrivateKey)
		if err != nil || !ok {
			return errors.New("the private key must be Ed25519")
		}
		defer clear(privateKey)
		_, err = fmt.Fprintln(os.Stdout, base64.StdEncoding.EncodeToString(ed25519.Sign(privateKey, payload)))
		return err
	case "verify":
		manifest := flags.String("manifest", update.ManifestFile, "Manifest file")
		signature := flags.String("signature", update.SignatureFile, "Signature file")
		key := flags.String("public-key", "", "Trusted Ed25519 public key")
		dir := flags.String("directory", ".", "Directory holding the release artifacts")
		artifact := flags.String("artifact", "", "Verify only this filename from the signed release manifest")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		return verify(*manifest, *signature, *key, *dir, *artifact)
	case "stage":
		return stageUpdate(flags, args[1:])
	case "receive-bootstrap":
		return receiveBootstrap(flags, args[1:])
	case "install-bootstrap":
		return installBootstrap(flags, args[1:])
	case "activate-bootstrap":
		return activateBootstrap(flags, args[1:])
	case "dependencies-manifest":
		return dependenciesManifest(flags, args[1:])
	case "install-dependencies":
		return installDependencies(flags, args[1:])
	case "receive-dependencies":
		return receiveDependencies(flags, args[1:])
	case "plan-node", "prepare-node":
		return nodeUpdate(flags, args[1:], args[0] == "prepare-node")
	case "install-node", "recover-node":
		return offlineNodeUpdate(flags, args[1:], args[0] == "recover-node")
	case "schedule-node", "scheduled-node", "cancel-scheduled-node", "apply-system-update", "control-boot-update", "run-boot-reboot", "refresh-host-boot-menu", "clean-node-updates":
		return bootNodeUpdateCommand(flags, args[1:])
	case "control-host-restart", "run-host-restart":
		return hostRestartCommand(flags, args[1:])
	case "check", "fetch":
		return gitHubUpdate(flags, args[1:], args[0] == "fetch")
	case "split-iso", "assemble-iso":
		return imageCommand(flags, args[1:], args[0] == "split-iso")
	case "fetch-iso":
		return fetchISO(flags, args[1:])
	case "inspect-bmc", "stage-bmc-media":
		return bmcMediaCommand(flags, args[1:], args[0] == "stage-bmc-media")
	case "stage-management-join", "fetch-management-join", "apply-management-join", "fetch-pxe-tpm-join", "pxe-tpm-identity":
		return managedJoinCommand(flags, args[1:], args[0])
	case "verify-pxe-boot-config":
		value := flags.String("config", "", "PXE management origin and TLS pin from the management panel")
		if err := parseFlags(flags, args[1:]); err != nil {
			return err
		}
		return nodejoin.ValidatePXEBootValue(*value)
	default:
		return errors.New("unknown release command")
	}
}

func verify(manifest, signature, key, directory, artifact string) error {
	body, err := smallFile(manifest)
	if err != nil {
		return err
	}
	sigBody, err := smallFile(signature)
	if err != nil {
		return err
	}
	decoded, err := update.DecodeSignature(sigBody)
	if err != nil {
		return err
	}
	public, err := loadPublicKey(key)
	if err != nil {
		return err
	}
	release, err := update.VerifyManifest(body, decoded, public)
	if err != nil {
		return err
	}
	root, err := os.OpenRoot(directory)
	if err != nil {
		return err
	}
	defer root.Close()
	if artifact != "" {
		if err := release.VerifyArtifact(root, artifact); err != nil {
			return err
		}
		_, err = fmt.Fprintf(os.Stdout, "Verified %s for BBHyper %s (%s)\n", artifact, release.Version, release.Channel)
		return err
	}
	if err := release.VerifyArtifacts(root); err != nil {
		return err
	}
	_, err = fmt.Fprintf(os.Stdout, "Verified BBHyper %s (%s)\n", release.Version, release.Channel)
	return err
}

func loadPublicKey(path string) (ed25519.PublicKey, error) {
	body, err := smallFile(path)
	if err != nil {
		return nil, errors.New("could not load the release key")
	}
	return update.ParsePublicKey(body)
}

func parseFlags(flags *flag.FlagSet, args []string) error {
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unexpected release arguments")
	}
	return nil
}

func keyBytes(path, tag string) ([]byte, error) {
	body, err := smallFile(path)
	if err != nil {
		return nil, errors.New("could not load the release key")
	}
	defer clear(body)
	block, remaining := pem.Decode(body)
	if block == nil || block.Type != tag || strings.TrimSpace(string(remaining)) != "" {
		return nil, errors.New("invalid release key PEM")
	}
	return block.Bytes, nil
}

func smallFile(path string) ([]byte, error) {
	return boundedFile(path, 128*1024)
}

func boundedFile(path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if err == nil && (len(data) == 0 || int64(len(data)) > limit) {
		err = errors.New("invalid release metadata file size")
	}
	return data, err
}
