package hostos

import "os"

const (
	RoleAllInOne = "all-in-one"
	RoleCompute  = "compute"
	RoleBackup   = "backup"
	RoleQuorum   = "quorum"
)

// InstallationRole reports the role selected by the native installer. A
// separately installed Debian agent may have no native role marker.
func InstallationRole() string {
	if _, err := os.Stat("/etc/bbhyper/quorum-only"); err == nil {
		return RoleQuorum
	}
	if _, err := os.Stat("/etc/bbhyper/backup-only"); err == nil {
		return RoleBackup
	}
	if _, err := os.Stat("/etc/bbhyper/compute-only"); err == nil {
		return RoleCompute
	}
	if _, err := os.Stat("/etc/bbhyper/manager.env"); err == nil {
		return RoleAllInOne
	}
	return ""
}

// GuestRuntimeAllowed preserves the runtime on separately installed agents.
func GuestRuntimeAllowed(role string) bool {
	return role != RoleBackup && role != RoleQuorum
}
