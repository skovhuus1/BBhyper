//go:build !linux

package network

import "context"

func InternetSharingReady() bool                   { return false }
func PrepareInternetSharing(context.Context) error { return errLinux }
func RunInternetSharing(context.Context) error     { return errLinux }
func StopInternetSharing(context.Context) error    { return errLinux }
