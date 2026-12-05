package redfish

import (
	"context"
	"errors"
	"slices"
)

const RegistrationMediaUser = "bbhyper-registration"

// AttachRegistration mounts the private registration disk in its own USB slot.
// The signed installer remains in the independently verified optical slot.
func (c *Client) AttachRegistration(ctx context.Context, system, uuid, path, address, credential string) error {
	if _, err := httpsURL(address); err != nil || len(credential) != 43 {
		return errors.New("provide authenticated HTTPS registration media")
	}
	host, slot, err := c.registrationSlot(ctx, system, uuid, path)
	if err != nil {
		return err
	}
	if slot.attached(address) {
		return nil
	}
	if !slot.empty() || slot.insertTarget() == "" {
		return errors.New("the selected Redfish USB slot is occupied")
	}
	return c.insertReadOnly(ctx, host, slot, insertMedia{Image: address, TransferProtocolType: "HTTPS",
		UserName: RegistrationMediaUser, Password: credential})
}

func (c *Client) ConfirmRegistration(ctx context.Context, system, uuid, path, address string) error {
	_, slot, err := c.registrationSlot(ctx, system, uuid, path)
	if err != nil {
		return err
	}
	if !slot.attached(address) {
		return errors.New("the selected Redfish USB slot does not contain read-only registration media")
	}
	return nil
}

func (c *Client) registrationSlot(ctx context.Context, system, uuid, path string) (computer, mediaSlot, error) {
	if err := ValidateInstallerTarget(system, uuid, path); err != nil {
		return computer{}, mediaSlot{}, err
	}
	host, slots, err := c.inspect(ctx, system, uuid)
	if err != nil {
		return computer{}, mediaSlot{}, err
	}
	index := slices.IndexFunc(slots, func(slot mediaSlot) bool { return slot.Path == path && slot.registrationUSB() })
	if host.PowerState != "Off" || index < 0 {
		return computer{}, mediaSlot{}, errors.New("registration media requires a powered-off system and a dedicated Redfish USB slot")
	}
	return host, slots[index], nil
}
