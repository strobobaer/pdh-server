//go:build integration

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"strings"
	"testing"

	"pdh/internal/modules/document"
	"pdh/internal/modules/protocol"
)

// D1b: Ein Protokoll trägt Dokument und Revision, aus der seine Vorlage stammt; das freigegebene PDF
// trägt seinen SHA-256; mit dem Rückfallschalter nimmt es wieder die mitgelieferte Vorlage.
func TestProtocolFromDocumentRevisionIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tech := e.person("pdoc", "", permFormsView, permFormsCreate, permFormsRelease, permFormsAdmin, "maintenance.view")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	e.h.StartDocuments(e.ctx)

	taskID, _ := e.task(tech)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	p := e.protocols(taskID)[0]
	var docID string
	var rev int
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(document_id::text, ''), COALESCE(document_revision, 0) FROM protocols WHERE id = $1::uuid`, p.ID).Scan(&docID, &rev))
	if docID == "" || rev < 1 {
		t.Fatalf("Entwurf ohne Dokument: %q Revision %d", docID, rev)
	}
	e.must(e.h.releaseProtocol(e.req(tech, "POST", "/", nil), p.ID))
	var pdf []byte
	var sum string
	e.must(e.pool.QueryRow(e.ctx, `SELECT pdf, COALESCE(pdf_sha256, '') FROM protocols WHERE id = $1::uuid`, p.ID).Scan(&pdf, &sum))
	h := sha256.Sum256(pdf)
	if sum != hex.EncodeToString(h[:]) {
		t.Errorf("pdf_sha256 %q passt nicht zum PDF", sum)
	}

	// Rückfallschalter: wieder die mitgelieferte Vorlage, ohne Dokument
	e.setting(settingFormsFallback, "1")
	taskID2, _ := e.task(tech)
	e.h.saveMaintenanceProtocol(e.ctx, taskID2, tech)
	q := e.protocols(taskID2)[0]
	var docID2 string
	e.must(e.pool.QueryRow(e.ctx, `SELECT COALESCE(document_id::text, '') FROM protocols WHERE id = $1::uuid`, q.ID).Scan(&docID2))
	if docID2 != "" {
		t.Errorf("mit Rückfallschalter trotzdem Dokument %q", docID2)
	}
}

// W3: Ein Protokoll lädt den Stempel seines Dokuments (Nummer, Revision, Historie); eine Vorlage mit ISO-Kopf
// bekommt den Kopf-Block und lässt sich mit diesem Stempel zeichnen.
func TestProtocolDocStampISOHeaderIntegration(t *testing.T) {
	e := newProtoEnv(t)
	tech := e.person("pdoc2", "", permFormsView, permFormsCreate, "maintenance.view")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	e.h.StartDocuments(e.ctx)
	taskID, _ := e.task(tech)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, tech)
	p := e.protocols(taskID)[0]
	if p.DocumentID == "" {
		t.Fatal("Protokoll ohne Dokument")
	}
	st := e.h.protoStamp(e.ctx, p)
	if st.Doc == nil || !strings.HasPrefix(st.Doc.Number, "FB-") || st.Doc.Revision != p.DocumentRevision {
		t.Fatalf("Stempel ohne Dokumentangaben: %+v", st.Doc)
	}
	rev, err := e.h.docStore().Revision(e.ctx, e.h.db, p.DocumentID, p.DocumentRevision)
	e.must(err)
	def := rev.Def
	def.Header.Style = document.HeaderISO
	tpl, err := def.ProtocolTemplate("t", p.Kind, "T")
	e.must(err)
	if len(tpl.Header) == 0 || tpl.Header[0].Type != protocol.ElDocHeader {
		t.Fatal("ISO-Kopf fehlt in der Vorlage")
	}
	if _, err := protocol.Render(tpl, p.Data, st); err != nil {
		t.Fatal(err)
	}
}

// W1: Empfänger außerhalb der Benutzerliste verlangen zusätzlich das Freigaberecht.
func TestProtocolExternalSendNeedsReleaseIntegration(t *testing.T) {
	e := newProtoEnv(t)
	boss := e.person("sx_boss", "", permFormsView, permFormsCreate, permFormsRelease, "maintenance.view")
	clerk := e.person("sx_clerk", "", permFormsView, permFormsCreate, "maintenance.view")
	e.warm()
	e.setting(settingProtoAutoMaint, "1")
	e.h.StartDocuments(e.ctx)
	taskID, _ := e.task(boss)
	e.h.saveMaintenanceProtocol(e.ctx, taskID, boss)
	p := e.protocols(taskID)[0]
	e.must(e.h.releaseProtocol(e.req(boss, "POST", "/", nil), p.ID))
	err := e.h.sendProtocolBy(e.req(clerk, "POST", "/", nil), p.ID, nil, []string{"extern@firma.de"})
	var refusal protoRefusal
	if !errors.As(err, &refusal) || !strings.Contains(string(refusal), "außerhalb der Benutzerliste") {
		t.Errorf("externer Versand ohne Freigaberecht: %v", err)
	}
}
