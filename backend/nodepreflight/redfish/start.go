package redfish

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"
)

type resetAction struct {
	Target        string   `json:"target"`
	AllowedValues []string `json:"ResetType@Redfish.AllowableValues"`
	ActionInfo    string   `json:"@Redfish.ActionInfo"`
}

type resetParameter struct {
	Name            string
	AllowableValues []string
}

func (c *Client) powerOnTarget(ctx context.Context, host computer) (string, error) {
	action := host.Actions["#ComputerSystem.Reset"]
	if action.Target != host.Path+"/Actions/ComputerSystem.Reset" {
		return "", errors.New("the physical system did not advertise its Redfish Reset action")
	}
	if len(action.AllowedValues) > 0 {
		if !slices.Contains(action.AllowedValues, "On") {
			return "", errors.New("the physical system did not advertise Redfish power-on")
		}
		return action.Target, nil
	}
	name, found := strings.CutPrefix(action.ActionInfo, host.Path+"/")
	if !found || !segment.MatchString(name) || !strings.HasSuffix(name, "ActionInfo") {
		return "", errors.New("the system did not advertise a valid Redfish Reset ActionInfo")
	}
	var info struct {
		reference
		Parameters []resetParameter
	}
	if err := c.request(ctx, http.MethodGet, action.ActionInfo, nil, &info); err != nil {
		return "", err
	}
	if info.Path != action.ActionInfo || !slices.ContainsFunc(info.Parameters, func(parameter resetParameter) bool {
		return parameter.Name == "ResetType" && slices.Contains(parameter.AllowableValues, "On")
	}) {
		return "", errors.New("the selected system did not confirm power-on through Reset ActionInfo")
	}
	return action.Target, nil
}

// PowerOnInstaller requires verified optical media and the confirmed one-time
// optical boot override. record persists intent before the first write.
func (c *Client) PowerOnInstaller(ctx context.Context, attachment Attachment, image VerifiedISO, record func() error) error {
	if image.url == "" || attachment.Slot == "" || attachment.Image != image.url || record == nil {
		return errors.New("verify and attach the installer ISO and provide a start record")
	}
	host, err := c.opticalAttachment(ctx, attachment.System, attachment.UUID, attachment.Slot, image)
	if err != nil {
		return err
	}
	if host.PowerState != "Off" || !host.Boot.opticalOnce() {
		return errors.New("power-on requires a powered-off system with confirmed one-time optical boot")
	}
	target, err := c.powerOnTarget(ctx, host)
	if err != nil {
		return err
	}
	if err := record(); err != nil {
		return fmt.Errorf("could not reserve the installer start: %w", err)
	}
	// A connection error can occur after the BMC accepted the request. Read
	// back the bound system in either case and leave the attempt recorded.
	postErr := c.request(ctx, http.MethodPost, target, []byte(`{"ResetType":"On"}`), nil)
	ctx, cancel := context.WithTimeout(ctx, attachTimeout)
	defer cancel()
	for {
		current, err := c.readSystem(ctx, host.Path, host.UUID)
		if err != nil {
			return fmt.Errorf("power-on was recorded; could not confirm the physical system state: %w", err)
		}
		switch current.PowerState {
		case "On":
			return nil
		case "PoweringOn":
		case "Off":
			if postErr != nil {
				return fmt.Errorf("power-on was recorded; the system still reports Off: %w", postErr)
			}
		default:
			return errors.New("power-on was recorded; the system returned an unexpected power state")
		}
		select {
		case <-ctx.Done():
			return errors.New("power-on was recorded; the system did not confirm On")
		case <-time.After(time.Second):
		}
	}
}
