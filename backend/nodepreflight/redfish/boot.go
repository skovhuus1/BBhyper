package redfish

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"time"
)

var entityTag = regexp.MustCompile(`^(W/)?"[!#-~]{1,256}"$`)

type bootOverride struct {
	Enabled        string   `json:"BootSourceOverrideEnabled"`
	Target         string   `json:"BootSourceOverrideTarget"`
	AllowedTargets []string `json:"BootSourceOverrideTarget@Redfish.AllowableValues"`
}

func (b bootOverride) opticalOnce() bool { return b.Enabled == "Once" && b.Target == "Cd" }

func (h computer) opticalBoot() (alreadySet bool, err error) {
	if h.PowerState != "Off" {
		return false, errors.New("the selected Redfish system must be powered off")
	}
	if h.Boot.opticalOnce() {
		return true, nil
	}
	if h.Boot.Enabled != "Disabled" {
		return false, errors.New("the Redfish system has an existing or unknown boot override")
	}
	if !slices.Contains(h.Boot.AllowedTargets, "Cd") || !entityTag.MatchString(h.ETag) {
		return false, errors.New("the Redfish system did not advertise a conditional optical boot override")
	}
	return false, nil
}

// SetOpticalBootOnce prepares the next boot from a confirmed read-only ISO.
func (c *Client) SetOpticalBootOnce(ctx context.Context, system, expectedUUID, slotPath string, image VerifiedISO) error {
	if image.url == "" || slotPath == "" {
		return errors.New("verify and attach the installer ISO before setting the boot override")
	}
	host, err := c.opticalAttachment(ctx, system, expectedUUID, slotPath, image)
	if err != nil {
		return err
	}
	already, err := host.opticalBoot()
	if err != nil || already {
		return err
	}
	body := []byte(`{"Boot":{"BootSourceOverrideEnabled":"Once","BootSourceOverrideTarget":"Cd"}}`)
	if _, err := c.exchange(ctx, http.MethodPatch, host.Path, body, host.ETag, nil); err != nil {
		return fmt.Errorf("one-time optical boot was not confirmed: %w", err)
	}
	ctx, cancel := context.WithTimeout(ctx, attachTimeout)
	defer cancel()
	for {
		current, err := c.readSystem(ctx, host.Path, host.UUID)
		if err != nil {
			return fmt.Errorf("could not confirm one-time optical boot: %w", err)
		}
		if current.Boot.opticalOnce() {
			return nil
		}
		if current.PowerState != "Off" || current.Boot.Enabled != "Disabled" {
			return errors.New("the system changed power state or selected a different boot override")
		}
		select {
		case <-ctx.Done():
			return errors.New("one-time optical boot is unconfirmed; inspect the system before retrying")
		case <-time.After(time.Second):
		}
	}
}

func (c *Client) opticalAttachment(ctx context.Context, system, uuid, slotPath string, image VerifiedISO) (computer, error) {
	host, slots, err := c.inspect(ctx, system, uuid)
	if err != nil {
		return computer{}, err
	}
	if !slices.ContainsFunc(slots, func(slot mediaSlot) bool {
		return slot.Path == slotPath && slot.attached(image.url)
	}) {
		return computer{}, errors.New("the chosen optical slot does not contain the verified read-only ISO")
	}
	if slices.ContainsFunc(slots, func(slot mediaSlot) bool {
		return slot.Path != slotPath && (slot.Inserted == nil || *slot.Inserted || slot.Image != "")
	}) {
		return computer{}, errors.New("the one-time optical boot target is ambiguous because another slot may contain media")
	}
	return c.readSystem(ctx, host.Path, host.UUID)
}
