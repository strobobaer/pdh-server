package web

import (
	"context"
	"strings"
	"testing"
)

// Änderungshinweis per Chat: Wer und wann beim Archivieren und Zurückholen sind technische
// Begleitangaben – sie machen kein „weitere Angaben geändert“.
func TestChangeMessageArchiveFields(t *testing.T) {
	h := &Handler{}
	mi := recordModuleInfo{Label: "Ticket", Path: "/tickets/"}
	msg := func(oldV, newV map[string]interface{}) string {
		c := queuedChange{kind: "update", oldV: oldV, newV: newV}
		for f := range newV {
			c.fields = append(c.fields, f)
		}
		return h.changeMessage(context.Background(), mi, "1", "T", "", []queuedChange{c})
	}
	arch := msg(map[string]interface{}{"archived_at": nil, "archived_by": nil}, map[string]interface{}{"archived_at": "2026-12-04", "archived_by": "u1"})
	if !strings.Contains(arch, "• archiviert") || strings.Contains(arch, "weitere Angaben") || strings.Count(arch, "•") != 1 {
		t.Errorf("archivieren: %s", arch)
	}
	back := msg(map[string]interface{}{"archived_at": "2026-12-04", "archived_by": "u1", "unarchived_at": nil},
		map[string]interface{}{"archived_at": nil, "archived_by": nil, "unarchived_at": "2026-12-05"})
	if !strings.Contains(back, "• aus dem Archiv geholt") || strings.Contains(back, "weitere Angaben") || strings.Count(back, "•") != 1 {
		t.Errorf("zurückholen: %s", back)
	}
	// nur Begleitangaben: kein leerer Hinweis
	if m := msg(map[string]interface{}{"unarchived_at": nil}, map[string]interface{}{"unarchived_at": "2026-12-05"}); m != "" {
		t.Errorf("nur unarchived_at: %s", m)
	}
	// andere unbekannte Felder bleiben „weitere Angaben“
	if m := msg(map[string]interface{}{"foo": 1}, map[string]interface{}{"foo": 2}); !strings.Contains(m, "weitere Angaben geändert") {
		t.Errorf("unbekanntes Feld: %s", m)
	}
}
