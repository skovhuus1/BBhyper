package update

// GuestRestartWitness identifies the Linux boots on either side of an approved
// restart that drained managed guests and sealed guest startup.
type GuestRestartWitness struct {
	OperationID string `json:"operationId"`
	NodeID      string `json:"nodeId"`
	OldBootID   string `json:"oldBootId"`
	NewBootID   string `json:"newBootId,omitempty"`
	Kind        string `json:"kind"`
}

const (
	guestRestartDirect = "restart"
	guestRestartUpdate = "update"
)

func (w GuestRestartWitness) Valid() bool {
	return w.validSource() && validBootID(w.NewBootID) && w.NewBootID != w.OldBootID
}

func (w GuestRestartWitness) validSource() bool {
	return validBootID(w.OperationID) && validBootID(w.NodeID) && validBootID(w.OldBootID) &&
		(w.Kind == guestRestartDirect || w.Kind == guestRestartUpdate)
}
