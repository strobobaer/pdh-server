//go:build integration

// Widgets „Geliehen“ und „Offene Leihen“ (0.82.413): Sicht wie im Reiter „Geliehen“.
package web

import (
	"context"
	"testing"

	"pdh/internal/core/users"
)

func TestBMLoanWidgets(t *testing.T) {
	b := newBMLoanEnv(t)
	late := b.issueLoan(t, "2")
	b.issueLoan(t, "1")
	b.e.exec(`UPDATE bm_loans SET due_on = $2::date WHERE movement_id = $1::uuid`, late, bmDay(-3))
	approver := b.e.user("bmapp", b.role, false)
	b.e.grant(approver, "bm.approve", b.deptA, true)
	stranger := b.e.user("bmfremd", b.role, false)
	b.e.warm()
	h := b.ctxHandler()
	load := func(uid string) (statData, []listItem) {
		t.Helper()
		ctx := context.WithValue(context.Background(), "user", &users.User{ID: uid, Role: users.Role(b.role)})
		s, err := loadStatLoans(h, ctx, uid, WidgetInstance{}, nil)
		b.e.must(err)
		l, err := loadListLoans(h, ctx, uid, WidgetInstance{}, nil)
		b.e.must(err)
		return s.(statData), l.([]listItem)
	}
	for name, uid := range map[string]string{"ausleihende Person": b.person, "Ausgabe A": b.issuer, "Freigabe A": approver} {
		s, l := load(uid)
		if s.Value != "2" || !s.Alert || len(l) != 2 {
			t.Errorf("%s: %+v, %d Zeilen", name, s, len(l))
			continue
		}
		if l[0].URL != "/bm?tab=geliehen&lot="+late || l[0].Badge == "" || l[1].Badge != "" {
			t.Errorf("%s: überfällige nicht zuerst: %+v", name, l)
		}
	}
	for name, uid := range map[string]string{"Ausgabe B (fremde Abteilung)": b.issuerB, "ohne Recht": stranger} {
		if s, l := load(uid); s.Value != "0" || s.Alert || len(l) != 0 {
			t.Errorf("%s sieht Leihen: %+v %+v", name, s, l)
		}
	}
}
