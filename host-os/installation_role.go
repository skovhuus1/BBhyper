package hostos

import "os"

const (
	RoleAllInOne = "all-in-one"
	RoleCompute  = "compute"
	RoleBackup   = "backup"
)

// InstallationRole reports the role selected by the native installer. A
// separately installed Debian agent may have no native role marker.
func InstallationRole() string {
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
