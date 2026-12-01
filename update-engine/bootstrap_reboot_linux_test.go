package update

import (
	"errors"
	"strings"
	"testing"
)

func TestGRUBKernelEntryRequiresAnUnambiguousOneTimeBoot(t *testing.T) {
	const kernel = "6.12.118+deb13-amd64"
	const partition = "1754ee4a-7ecc-4d3a-97dd-b20eea74dce8"
	const menu = `submenu 'Advanced options for Debian GNU/Linux' $menuentry_id_option 'gnulinux-advanced-` + partition + `' {
	menuentry 'Debian GNU/Linux, with Linux 6.12.118+deb13-cloud-amd64' $menuentry_id_option 'gnulinux-6.12.118+deb13-cloud-amd64-advanced-` + partition + `' {
	}
	menuentry 'Debian GNU/Linux, with Linux 6.12.118+deb13-amd64' $menuentry_id_option 'gnulinux-` + kernel + `-advanced-` + partition + `' {
	}
	menuentry 'Debian GNU/Linux, with Linux 6.12.118+deb13-amd64 (recovery mode)' $menuentry_id_option 'gnulinux-` + kernel + `-recovery-` + partition + `' {
	}
}
`
	const prefix = `if [ "${next_entry}" ] ; then
    set default="${next_entry}"
    set next_entry=
    save_env next_entry
fi
`
	want := "gnulinux-advanced-" + partition + ">gnulinux-" + kernel + "-advanced-" + partition
	if got, err := grubKernelEntry(prefix+menu, kernel); err != nil || got != want {
		t.Fatalf("boot entry = %q, err = %v", got, err)
	}
	for label, config := range map[string]string{
		"no one-time boot support": menu,
		"duplicate target":         prefix + menu + menu,
		"missing menu":             prefix,
		"recovery entry only":      prefix + strings.ReplaceAll(menu, "gnulinux-"+kernel+"-advanced-", "gnulinux-"+kernel+"-recovery-"),
	} {
		t.Run(label, func(t *testing.T) {
			if _, err := grubKernelEntry(config, kernel); !errors.Is(err, ErrBootstrapBootloader) {
				t.Errorf("unsafe boot selection accepted: %v", err)
			}
		})
	}
}
