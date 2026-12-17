//go:build integration

package web

import (
	"crypto/sha256"
	"encoding/hex"
	"testing"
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
