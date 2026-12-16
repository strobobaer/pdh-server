package web

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/jackc/pgx/v5"
)

// Verteilcodes für den Bildschirmschoner unter Windows (Weg 2, Migration 356): ein Code koppelt bis zu 50 PCs
// innerhalb von 24 Stunden an ein Schoner-Profil; jeder PC bekommt dabei einen eigenen Geräteeintrag mit eigenem
// Geheimnis und bleibt einzeln sperrbar. Gespeichert wird nur der Hash des Codes.

const (
	permSaverWindows = "screensaver.windows"
	pcCodeLen        = 12 // angezeigt XXXX-XXXX-XXXX (60 Bit)
	pcCodeMaxUses    = 50
	pcCodeMaxHours   = 24
	pcClientKind     = "schoner-pc"
)

type pcCode struct {
	ID, ProfileID, ProfileName string
	MaxUses, Uses              int
	ExpiresAt                  time.Time
	Revoked, Expired           bool
}

// Status: Anzeige in der Liste.
func (c pcCode) Status() string {
	switch {
	case c.Revoked:
		return "zurückgezogen"
	case c.Expired:
		return "abgelaufen"
	case c.Uses >= c.MaxUses:
		return "aufgebraucht"
	}
	return "gültig"
}

var (
	errPCCodeUses  = fmt.Errorf("Ein Verteilcode gilt für 1 bis %d PCs.", pcCodeMaxUses)
	errPCCodeHours = fmt.Errorf("Ein Verteilcode gilt 1 bis %d Stunden.", pcCodeMaxHours)
)

// newPCCode: 12 Zeichen aus pairingAlphabet (b%32 ohne Verzerrung), ohne Bindestriche.
func newPCCode() (string, error) {
	b := make([]byte, pcCodeLen)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	for i := range b {
		b[i] = pairingAlphabet[b[i]%32]
	}
	return string(b), nil
}

// formatPCCode zeigt den Code als XXXX-XXXX-XXXX.
func formatPCCode(c string) string {
	if len(c) != pcCodeLen {
		return c
	}
	return c[:4] + "-" + c[4:8] + "-" + c[8:]
}

// hashPCCode: hex(sha256("pdh-schoner-code:"+normalisiert)).
func hashPCCode(c string) string {
	sum := sha256.Sum256([]byte("pdh-schoner-code:" + normalizePairingCode(c)))
	return hex.EncodeToString(sum[:])
}

// createPCCode legt einen Verteilcode an. Die Herkunftsprüfung („nur aus dem Firmennetz“) und das Recht prüft der
// Aufrufer (Seite). Liefert den Code im Klartext – danach ist er nie wieder lesbar.
func (h *Handler) createPCCode(ctx context.Context, profileID string, maxUses, hours int, by string) (code, id string, err error) {
	if maxUses < 1 || maxUses > pcCodeMaxUses {
		return "", "", errPCCodeUses
	}
	if hours < 1 || hours > pcCodeMaxHours {
		return "", "", errPCCodeHours
	}
	if code, err = newPCCode(); err != nil {
		return "", "", err
	}
	err = h.db.QueryRow(ctx, `INSERT INTO screensaver_pc_codes (code_sha256, profile_id, max_uses, expires_at, created_by)
		SELECT $1, p.id, $3, NOW() + make_interval(hours => $4), NULLIF($5, '')::uuid
		  FROM screensaver_profiles p WHERE p.id = $2::uuid
		RETURNING id::text`, hashPCCode(code), profileID, maxUses, hours, by).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", "", errors.New("Profil nicht gefunden.")
	}
	if err != nil {
		return "", "", err
	}
	h.addHistory(ctx, "screensaver_pc_code", id, "created", "", "", fmt.Sprintf("%d PCs, %d h", maxUses, hours),
		"Verteilcode für den Bildschirmschoner erzeugt", by)
	return code, id, nil
}

// revokePCCode zieht einen Verteilcode zurück (bereits gekoppelte PCs bleiben gekoppelt).
func (h *Handler) revokePCCode(ctx context.Context, id, by string) error {
	tag, err := h.db.Exec(ctx, `UPDATE screensaver_pc_codes SET revoked_at = NOW() WHERE id = $1::uuid AND revoked_at IS NULL`, id)
	if err != nil {
		return err
	}
	if tag.RowsAffected() == 0 {
		return errors.New("Verteilcode nicht gefunden oder schon zurückgezogen.")
	}
	h.addHistory(ctx, "screensaver_pc_code", id, "revoked", "", "", "", "Verteilcode zurückgezogen", by)
	return nil
}

// listPCCodes: Codes der Profile, offene und die der letzten 7 Tage, neueste zuerst.
func (h *Handler) listPCCodes(ctx context.Context, profileIDs []string) ([]pcCode, error) {
	if len(profileIDs) == 0 {
		return nil, nil
	}
	rows, err := h.db.Query(ctx, `SELECT c.id::text, c.profile_id::text, p.name, c.max_uses, c.uses, c.expires_at,
			c.revoked_at IS NOT NULL, c.expires_at <= NOW()
		FROM screensaver_pc_codes c JOIN screensaver_profiles p ON p.id = c.profile_id
		WHERE c.profile_id = ANY($1::uuid[]) AND (c.expires_at > NOW() - interval '7 days')
		ORDER BY c.created_at DESC LIMIT 200`, profileIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []pcCode
	for rows.Next() {
		var c pcCode
		if err := rows.Scan(&c.ID, &c.ProfileID, &c.ProfileName, &c.MaxUses, &c.Uses, &c.ExpiresAt, &c.Revoked, &c.Expired); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// saverWindowsMay: das Recht „Bildschirmschoner für Windows“ für ein Profil – in dessen Abteilung (samt
// Unterabteilungen), Profil ohne Abteilung („Allgemein“) nur mit dem Recht überall (Entscheidung 4).
func (h *Handler) saverWindowsMay(r *http.Request, p saverProfile) bool {
	if h.rbac == nil || !h.hasPerm(r, permSaverWindows) {
		return false
	}
	if p.DepartmentID == "" {
		return h.stockPermAll(r, permSaverWindows)
	}
	return h.hasPermIn(r, permSaverWindows, []string{p.DepartmentID})
}
