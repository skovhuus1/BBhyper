//go:build !linux

package compute

import "context"

func ControlRolloutMove(context.Context, RolloutMove) (RolloutMove, error) {
	return RolloutMove{}, ErrFailoverState
}
