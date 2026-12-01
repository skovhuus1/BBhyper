package update

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
)

var ErrBootUpdateChanged = errors.New("the host update reservation changed before this request was applied")

type BootNodeUpdate struct {
	PlanID        string `json:"planId"`
	Channel       string `json:"channel"`
	Version       string `json:"version"`
	State         string `json:"state"`
	ScheduledBoot string `json:"scheduledBoot"`
	ReplaceConfig bool   `json:"replaceConfig"`
	Error         string `json:"error,omitempty"`
	OperationID   string `json:"operationId,omitempty"`
}

func (u BootNodeUpdate) Valid() bool {
	if !ValidID(u.PlanID) || !ValidVersion(u.Version) || !ValidChannel(u.Channel) || !validBootID(u.ScheduledBoot) ||
		(u.OperationID != "" && !validBootID(u.OperationID)) || len(u.Error) > 1024 {
		return false
	}
	switch u.State {
	case "scheduled", "installed", "failed", "recovery_required", "canceled", "not_scheduled":
		return true
	}
	return false
}

// BootNodeObservation distinguishes an observed empty reservation from a host
// whose reservation could not be read.
type BootNodeObservation struct {
	Update   *BootNodeUpdate `json:"update"`
	Revision string          `json:"revision"`
}

func ObserveBootNode(u *BootNodeUpdate) BootNodeObservation {
	data, _ := json.Marshal(u)
	digest := sha256.Sum256(data)
	return BootNodeObservation{Update: u, Revision: hex.EncodeToString(digest[:])}
}

func (o BootNodeObservation) Valid() bool {
	return (o.Update == nil || o.Update.Valid()) && o.Revision == ObserveBootNode(o.Update).Revision
}

type BootNodeCommand struct {
	Action        string `json:"action"`
	PlanID        string `json:"planId"`
	Revision      string `json:"revision"`
	OperationID   string `json:"operationId"`
	Channel       string `json:"channel,omitempty"`
	ReplaceConfig bool   `json:"replaceConfig,omitempty"`
}

type BootNodeResponse struct {
	Update *BootNodeUpdate `json:"update,omitempty"`
	Code   string          `json:"code,omitempty"`
}

func (c BootNodeCommand) Valid() bool {
	if !ValidID(c.PlanID) || !ValidID(c.Revision) || !validBootID(c.OperationID) {
		return false
	}
	return (c.Action == "schedule" && ValidChannel(c.Channel)) ||
		(c.Action == "cancel" && c.Channel == "" && !c.ReplaceConfig)
}

func (c BootNodeCommand) MatchesResult(u BootNodeUpdate) bool {
	return u.Valid() && u.PlanID == c.PlanID && u.OperationID == c.OperationID &&
		((c.Action == "schedule" && u.Channel == c.Channel && u.ReplaceConfig == c.ReplaceConfig) ||
			(c.Action == "cancel" && u.State == "canceled"))
}

func validBootID(id string) bool {
	if len(id) != 36 || id[8] != '-' || id[13] != '-' || id[18] != '-' || id[23] != '-' {
		return false
	}
	decoded, err := hex.DecodeString(strings.ReplaceAll(id, "-", ""))
	return err == nil && len(decoded) == 16 && strings.ToLower(id) == id
}
