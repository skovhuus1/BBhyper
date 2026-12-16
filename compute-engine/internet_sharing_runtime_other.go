//go:build !linux

package compute

import "context"

func PrepareInternetSharingRuntime(context.Context) error { return nil }

func PrepareInternetSharingDependencies(context.Context) error { return nil }
