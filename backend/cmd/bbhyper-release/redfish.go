package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"virtualization-platform/backend/nodepreflight/redfish"
	update "virtualization-platform/update-engine"
)

func bmcMediaCommand(flags *flag.FlagSet, args []string, stage bool) error {
	origin := flags.String("origin", "", "HTTPS origin of the BMC")
	system := flags.String("system", "", "Redfish path of the physical system")
	uuid := flags.String("uuid", "", "Expected physical system UUID")
	certPath := flags.String("bmc-ca", "", "Trusted BMC certificate in PEM format")
	user := flags.String("username", "", "Redfish account name")
	passPath := flags.String("password-file", "", "File containing the Redfish password")
	var slot, imageURL, mediaCA, manifest, signature, key *string
	var bootOnce, powerOn *bool
	var recordPath *string
	if stage {
		slot = flags.String("slot", "", "Exact optical slot path, required when selection is ambiguous")
		imageURL = flags.String("iso-url", "", "Immutable HTTPS URL of the complete installer ISO")
		mediaCA = flags.String("media-ca", "", "Trusted ISO server certificate in PEM format (optional)")
		manifest = flags.String("manifest", "", "Signed release manifest file")
		signature = flags.String("signature", "", "Manifest signature file")
		key = flags.String("public-key", "", "Trusted release Ed25519 public key")
		bootOnce = flags.Bool("boot-once", false, "Select the verified optical media for the next boot")
		powerOn = flags.Bool("power-on", false, "Power on after confirming the read-only ISO and one-time boot")
		recordPath = flags.String("start-record", "", "Persistent local record for the single power-on attempt")
	}
	if err := parseFlags(flags, args); err != nil {
		return err
	}
	if *origin == "" || *system == "" || *uuid == "" || *certPath == "" || *user == "" || *passPath == "" {
		return errors.New("provide --origin, --system, --uuid, --bmc-ca, --username and --password-file")
	}
	if stage && (*imageURL == "" || *manifest == "" || *signature == "" || *key == "") {
		return errors.New("provide --iso-url, --manifest, --signature and --public-key")
	}
	if stage && (*powerOn && (!*bootOnce || *recordPath == "") || !*powerOn && *recordPath != "") {
		return errors.New("use --boot-once and --start-record with --power-on")
	}
	cert, err := smallFile(*certPath)
	if err != nil {
		return err
	}
	password, err := boundedFile(*passPath, 4096)
	if err != nil {
		return errors.New("could not read the Redfish password file")
	}
	defer clear(password)
	client, err := redfish.New(*origin, *user, string(bytes.TrimRight(password, "\r\n")), cert)
	if err != nil {
		return err
	}
	signals, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	ctx, cancel := context.WithTimeout(signals, 20*time.Minute)
	defer cancel()
	report, err := client.Inspect(ctx, *system, *uuid)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(os.Stdout)
	if !stage {
		return encoder.Encode(report)
	}
	payload, err := smallFile(*manifest)
	if err != nil {
		return err
	}
	encodedSignature, err := smallFile(*signature)
	if err != nil {
		return err
	}
	sig, err := update.DecodeSignature(encodedSignature)
	if err != nil {
		return err
	}
	public, err := loadPublicKey(*key)
	if err != nil {
		return err
	}
	var start bmcStartRecord
	if *powerOn {
		release, err := update.VerifyManifest(payload, sig, public)
		if err != nil {
			return err
		}
		start = bmcStartRecord{Origin: strings.TrimSuffix(*origin, "/"), System: report.System,
			UUID: report.UUID, Image: *imageURL, Version: release.Version, ReleaseCommit: release.Commit}
		for _, asset := range release.Artifacts {
			if asset.Name == update.Image {
				start.SHA256 = asset.SHA256
				break
			}
		}
		prior, err := readBMCStartRecord(*recordPath)
		if err != nil {
			return err
		}
		if prior != nil {
			if *slot != "" && prior.Slot != *slot {
				return errors.New("the start record belongs to a different optical slot")
			}
			start.Slot = prior.Slot
			if start != *prior {
				return errors.New("the start record belongs to another system or signed installer")
			}
			return writeBMCStart(encoder, start, report.PowerState, true)
		}
	}
	if report.PowerState != "Off" {
		return errors.New("the selected Redfish system must be powered off")
	}
	if *bootOnce && !report.CanSetBootOnce {
		return errors.New("one-time optical boot is unavailable on the selected Redfish system")
	}
	var mediaCert []byte
	if *mediaCA != "" {
		mediaCert, err = smallFile(*mediaCA)
		if err != nil {
			return err
		}
	}
	image, err := redfish.VerifyISO(ctx, *imageURL, mediaCert, payload, sig, public)
	if err != nil {
		return err
	}
	attached, err := client.Attach(ctx, *system, *uuid, *slot, image)
	if err != nil {
		return err
	}
	if *bootOnce {
		if err := client.SetOpticalBootOnce(ctx, attached.System, attached.UUID, attached.Slot, image); err != nil {
			return fmt.Errorf("installer ISO is mounted at %s; %w", attached.Slot, err)
		}
	}
	if *powerOn {
		start.Slot = attached.Slot
		if err := client.PowerOnInstaller(ctx, attached, image, func() error {
			return createBMCStartRecord(*recordPath, start)
		}); err != nil {
			return fmt.Errorf("installer ISO is mounted at %s; %w", attached.Slot, err)
		}
		return writeBMCStart(encoder, start, "On", false)
	}
	return encoder.Encode(struct {
		redfish.Attachment
		Version  string `json:"version"`
		SHA256   string `json:"sha256"`
		BootOnce bool   `json:"bootOnce,omitempty"`
	}{attached, image.Version, image.SHA256, *bootOnce})
}
