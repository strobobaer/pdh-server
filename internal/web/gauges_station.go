package web

import (
	"context"
	"net/http"
	"slices"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Messmittel, Kalibrierstelle und fester Einsatzort (0.82.151, Migration 275):
//
//   - extern: Lieferanten und Hersteller mit dem Kennzeichen „Prüfdienst“;
//   - intern: Abteilungen mit dem Kennzeichen „Interne Prüfstelle“ und namentlich genannten
//     Prüfverantwortlichen. Nie beides.
//   - Ein gespeicherter Wert, dem das Kennzeichen inzwischen fehlt, bleibt beim Speichern erhalten.
//   - Eine interne Kalibrierung tragen nur die Prüfverantwortlichen dieser Prüfstelle und
//     Messmittel-Administratoren ein (zusätzlich zum Recht gauges.calibrate).

// gaugeAtSite: Wert der Auswahl „Aufbewahrungsort“ für „Einsatzort (fest verbaut)“.
const gaugeAtSite = "einsatzort"

const gaugeStateInternalLabel = "Bei interner Prüfstelle"

// gaugeStationRef: gewählte Kalibrierstelle (höchstens eines der beiden Felder).
type gaugeStationRef struct{ Partner, Dept string }

// gaugeStationFrom: liest die Auswahl. calib_source „extern“ oder „intern“ bestimmt, welches Feld
// zählt (das andere ist nur ausgeblendet); ohne Angabe zählt das ausgefüllte, beide sind ein Fehler.
func gaugeStationFrom(r *http.Request, partnerField string) (gaugeStationRef, string) {
	s := gaugeStationRef{Partner: strings.TrimSpace(r.FormValue(partnerField)), Dept: strings.TrimSpace(r.FormValue("calib_department_id"))}
	switch r.FormValue("calib_source") {
	case "extern":
		s.Dept = ""
	case "intern":
		s.Partner = ""
		if s.Dept == "" {
			return s, "Bitte die interne Prüfstelle wählen"
		}
	case "":
		if s.Partner != "" && s.Dept != "" {
			return s, "Bitte entweder eine externe oder eine interne Kalibrierstelle wählen"
		}
	default:
		return s, "Ungültige Auswahl"
	}
	if (s.Partner != "" && !isUUIDString(s.Partner)) || (s.Dept != "" && !isUUIDString(s.Dept)) {
		return s, "Ungültige Auswahl"
	}
	return s, ""
}

// gaugeStationIgnored: ohne Skript sind beide Listen sichtbar. Steht in der nicht eingestellten Liste
// etwas anderes als der gespeicherte Wert, hat die Person dort gewählt und die Umschaltung vergessen –
// dann wird abgelehnt, statt die Wahl still zu verwerfen. Mit Skript ist die andere Liste abgeschaltet.
func gaugeStationIgnored(r *http.Request, partnerField string, keep gaugeStationRef) string {
	switch r.FormValue("calib_source") {
	case "extern":
		if v := strings.TrimSpace(r.FormValue("calib_department_id")); v != "" && !strings.EqualFold(v, keep.Dept) {
			return "Du hast eine interne Prüfstelle gewählt, die Umschaltung steht aber auf „Extern“. Bitte auf „Intern“ stellen oder die Auswahl der Prüfstelle leeren."
		}
	case "intern":
		if v := strings.TrimSpace(r.FormValue(partnerField)); v != "" && !strings.EqualFold(v, keep.Partner) {
			return "Du hast eine externe Firma gewählt, die Umschaltung steht aber auf „Intern“. Bitte auf „Extern“ stellen oder die Auswahl der Firma leeren."
		}
	}
	return ""
}

type gaugeQuerier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// gaugeStationCheck: ist das Gewählte wirklich gekennzeichnet? keep = bisher gespeicherte Werte, die
// auch ohne Kennzeichen bleiben dürfen.
func gaugeStationCheck(ctx context.Context, q gaugeQuerier, s, keep gaugeStationRef) (string, error) {
	var ok bool
	if s.Partner != "" && !strings.EqualFold(s.Partner, keep.Partner) {
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM business_partners WHERE id = $1::uuid AND is_test_service AND active)`, s.Partner).Scan(&ok); err != nil {
			return "", err
		}
		if !ok {
			return "Diese Firma ist nicht als Prüfdienst gekennzeichnet", nil
		}
	}
	if s.Dept != "" && !strings.EqualFold(s.Dept, keep.Dept) {
		if err := q.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM departments WHERE id = $1::uuid AND is_test_lab AND active)`, s.Dept).Scan(&ok); err != nil {
			return "", err
		}
		if !ok {
			return "Diese Abteilung ist nicht als interne Prüfstelle gekennzeichnet", nil
		}
	}
	return "", nil
}

// gaugeMayCalibrateInternal: Prüfverantwortliche der Prüfstelle oder Messmittel-Administrator (das
// Recht gauges.calibrate prüft der Aufrufer).
func (h *Handler) gaugeMayCalibrateInternal(r *http.Request, q gaugeQuerier, gaugeID, dept string) (bool, error) {
	if h.gaugeCan(r, permGaugesAdmin, gaugeID) {
		return true, nil
	}
	var ok bool
	err := q.QueryRow(r.Context(), `SELECT EXISTS (SELECT 1 FROM department_test_officers WHERE department_id = $1::uuid AND user_id = NULLIF($2,'')::uuid)`,
		dept, getUser(r).ID).Scan(&ok)
	return ok, err
}

// gaugePartnerOptions: Prüfdienste, dazu der gespeicherte Partner.
func (h *Handler) gaugePartnerOptions(ctx context.Context, stored string) []partnerOption {
	return h.simpleOptions(ctx, `SELECT id::text, name || CASE WHEN approval_status = 'blocked' THEN ' (gesperrt)' ELSE '' END
		FROM business_partners WHERE (is_test_service AND active) OR id = NULLIF($1,'')::uuid ORDER BY lower(name), id`, stored)
}

// gaugeLabOptions: interne Prüfstellen mit ihren Prüfverantwortlichen, dazu die gespeicherte.
// onlyOfficer != "": nur Prüfstellen, in denen diese Person prüfverantwortlich ist.
func (h *Handler) gaugeLabOptions(ctx context.Context, stored, onlyOfficer string) []partnerOption {
	return h.simpleOptions(ctx, `SELECT d.id::text, d.name || COALESCE(' (' || (SELECT string_agg(TRIM(u.first_name || ' ' || u.last_name), ', ' ORDER BY u.last_name, u.first_name)
			FROM department_test_officers o JOIN users u ON u.id = o.user_id AND u.active WHERE o.department_id = d.id) || ')', '')
		FROM departments d
		WHERE ((d.is_test_lab AND d.active) OR d.id = NULLIF($1,'')::uuid)
		  AND ($2::text = '' OR EXISTS (SELECT 1 FROM department_test_officers o WHERE o.department_id = d.id AND o.user_id = NULLIF($2::text,'')::uuid))
		ORDER BY lower(d.name), d.id`, stored, onlyOfficer)
}

// gaugePlace: Anzeige bei „Einsatzort (fest verbaut)“ statt eines Lagerorts. Eine Anlage einer
// anderen Abteilung (außerhalb der Messmittel-Sicht der Person) erscheint ohne Namen. Vor dem
// Aufruf steht der Anlagenpfad in InfraPath.
func gaugePlace(g *gaugeRec, lang string, sight stockScope) {
	if !g.Fixed {
		return
	}
	if g.InfraID != "" && !sight.All && len(g.InfraDepts) > 0 &&
		!slices.ContainsFunc(g.InfraDepts, func(d string) bool { return deptListHas(d, sight.Depts) }) {
		g.InfraPath = tr(lang, movesForeign)
	}
	switch {
	case g.InfraID != "" && g.InfraPath != "":
		g.StoragePath = tr(lang, "Einsatzort") + ": " + g.InfraPath
	case g.InfraID == "" && g.DeptName != "":
		g.StoragePath = tr(lang, "fest verbaut") + ": " + g.DeptName
	default:
		g.StoragePath = tr(lang, "Einsatzort (fest verbaut)")
	}
}
