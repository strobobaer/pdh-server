//go:build integration

package web

import (
	"context"
	"testing"
)

func TestSaverPCCodeLifecycle(t *testing.T) {
	e := newATEnv(t)
	h := e.saverH()
	admin := e.user("pcCodeAdm", "admin", false)
	p, err := h.createSaverProfile(e.ctx, "PC-Code "+e.sfx, e.dept("PCCode"), admin)
	e.must(err)
	e.saverCleanup(p)
	t.Cleanup(func() { _ = h.deleteSaverProfile(context.Background(), p.ID, admin) })
	code, id, err := h.createPCCode(e.ctx, p.ID, 50, 24, admin)
	e.must(err)
	if len(normalizePairingCode(code)) != pcCodeLen || len(formatPCCode(code)) != pcCodeLen+2 {
		t.Fatalf("Code %q", code)
	}
	if n := mustInt(e, `SELECT count(*) FROM screensaver_pc_codes WHERE id = $1::uuid AND code_sha256 = $2 AND max_uses = 50`, id, hashPCCode(code)); n != 1 {
		t.Fatal("Code nicht als Hash gespeichert")
	}
	if hashPCCode(formatPCCode(code)) != hashPCCode(code) || hashPCCode(" "+code+" ") != hashPCCode(code) {
		t.Fatal("Schreibweise des Codes ändert den Hash")
	}
	for _, bad := range [][2]int{{0, 24}, {51, 24}, {10, 0}, {10, 25}} {
		if _, _, err := h.createPCCode(e.ctx, p.ID, bad[0], bad[1], admin); err == nil {
			t.Fatalf("Grenzen %v angenommen", bad)
		}
	}
	if _, _, err := h.createPCCode(e.ctx, "00000000-0000-0000-0000-000000000000", 1, 1, admin); err == nil {
		t.Fatal("Code für unbekanntes Profil angelegt")
	}
	e.must(h.revokePCCode(e.ctx, id, admin))
	if err := h.revokePCCode(e.ctx, id, admin); err == nil {
		t.Fatal("zweimal zurückgezogen ohne Fehler")
	}
	codes, err := h.listPCCodes(e.ctx, []string{p.ID})
	e.must(err)
	if len(codes) != 1 || !codes[0].Revoked || codes[0].Status() != "zurückgezogen" || codes[0].ProfileName != p.Name {
		t.Fatalf("Liste: %+v", codes)
	}
	if d, err := h.recordDepartmentsErr(e.ctx, "screensaver_pc_code", id); err != nil || len(d) != 1 || d[0] != p.DepartmentID {
		t.Fatalf("Abteilung des Codes: %v %v", d, err)
	}
}
