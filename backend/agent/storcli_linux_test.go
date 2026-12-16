package agent

import (
	"strings"
	"testing"
)

func TestHardwareRAIDGroups(t *testing.T) {
	const raw = `{"Controllers":[{"Command Status":{"Controller":2,"Status":"Success"},"Response Data":{"VD LIST":[{"DG/VD":"1/6","TYPE":"RAID5","State":"Pdgd"},{"DG/VD":"2/7","TYPE":"RAID1","State":"Optl"}],"PD LIST":[{"EID:Slt":"8:1","DG":1,"State":"Onln"},{"EID:Slt":"8:2","DG":"1","State":"OffLn"},{"EID:Slt":"8:3","DG":2,"State":"Onln"},{"EID:Slt":"8:4","DG":2,"State":"unknown"}]}}]}`
	var h HostHardware
	h.parseControllers([]byte(raw))
	if !h.valid() || len(h.RAID) != 2 || h.RAID[0].Name != "C2/DG1/VD6" || h.RAID[0].State != "degraded" || len(h.RAID[0].Members) != 2 || !h.RAID[0].Members["8:2"] || h.RAID[1].State != "optimal" || len(h.RAID[1].Members) != 1 {
		t.Fatalf("controller: %+v", h.RAID)
	}
	for _, bad := range []string{raw[:len(raw)-1], strings.ReplaceAll(raw, "Success", "Failure"), strings.ReplaceAll(raw, "2/7", "1/6")} {
		h = HostHardware{}
		h.parseControllers([]byte(bad))
		if len(h.RAID) > 0 {
			t.Fatal("unconfirmed hardware state", h.RAID)
		}
	}
}
