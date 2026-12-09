//go:build !linux

package network

import "context"

func PreviewPortMirror(context.Context, PortMirror) (PortMirrorPlan, error) {
	return PortMirrorPlan{}, errLinux
}
func ApplyPortMirror(context.Context, PortMirrorPlan) error { return errLinux }
func StopPortMirror(context.Context, string) error          { return errLinux }

func ListPortMirrors(context.Context) ([]PortMirrorPlan, error) { return nil, errLinux }
