package web

import (
	"testing"
)

func TestPurgeGateRules(t *testing.T) {
	const id = "01a2028a-49f9-7fc1-8d31-5c44d7a7ec2b"
	cases := []struct{ path, ref string }{
		{"/sync/imports/" + id + "/preview", syncRef},
		{"/sync/imports/" + id + "/run", syncRef},
		{"/sync/imports/orphan/" + id + "/preview", gateEverywhere},
		{"/sync/imports/orphan/" + id + "/run", gateEverywhere},
	}
	for _, c := range cases {
		_, perm, ref, _, ok := matchGate("POST", c.path)
		if !ok || perm != permSyncAdmin || ref != c.ref {
			t.Errorf("%s: Schranke %q/%q (gefunden %v), erwartet %s/%s", c.path, perm, ref, ok, permSyncAdmin, c.ref)
		}
	}
	if _, _, _, id2, _ := matchGate("POST", "/sync/imports/"+id+"/run"); id2 != id {
		t.Errorf("Profil-Kennung aus dem Pfad: %q", id2)
	}
}

func TestPurgeAreaAdminPerms(t *testing.T) {
	for kind, want := range map[string]string{"ticket": "tickets.admin", "fault": "faults.admin", setupRef: permSetupAdmin, "downtime": permDowntimeAdmin} {
		if areaAdminPerm[kind] != want {
			t.Errorf("areaAdminPerm[%s] = %q, erwartet %q", kind, areaAdminPerm[kind], want)
		}
	}
}
