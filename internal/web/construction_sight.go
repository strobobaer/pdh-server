package web

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
)

// Projektmodus B1: Anlagen im Bau (Migration 258). Dieser Teil hält den Stand aller
// Anlagen im Bau je Server (Schnappschuss, 30 s) und leitet daraus je Person eine Sicht ab:
// welche Anlagen sind für sie gesperrt, bei welchen ist sie Mitglied, wo gilt die
// Abteilungsgrenze nicht. Regel: bei jedem Fehler gesperrt, nie offen.

const (
	permConstruction = "infrastructure.construction" // Sonderrecht: ohne Mitgliedschaft ansehen und bearbeiten
	permInvest       = "infrastructure.invest"       // Mitglieder bearbeiten abteilungsübergreifend

	msgConstructionLocked = "Kein Zugriff: Die Anlage ist im Bau – Zugang nur für Projektmitglieder."

	// constructionTTL: so lange gilt der Schnappschuss. Am eigenen Server wirkt eine Änderung
	// sofort (forgetConstruction), am anderen Server spätestens danach.
	constructionTTL = 30 * time.Second
	// constructionRetry: nach einem Ladefehler mit früherem Stand wird nach dieser Zeit neu versucht.
	constructionRetry = 5 * time.Second
)

// constructionExempt: Datensatz-Typen, die der Sperre nicht folgen (Schlüssel wie in
// scopeTables); Wert = Grund. Sie folgen nur ihren eigenen Rechten samt Abteilung. Eine
// Liste für Listen, Datensatz-Rechte und Wächter. esppdh_device steht bewusst nicht darin.
var constructionExempt = map[string]string{
	"project":  "Entwurf 4.3: Projektname nur mit Sicht auf das Projekt",
	"it_asset": "Entscheidung des Anwenders 05.12.2026: Sichtbar mit Fachrecht",
	meterRef:   "Entscheidung des Anwenders 05.12.2026: Sichtbar mit Fachrecht",
}

// constructionInfo: eine Anlage im Bau (selbst oder darunter).
type constructionInfo struct {
	ProjectID string // Projekt, dem die Anlage gehört
	RootID    string // oberster Knoten im Bau (trägt das Kennzeichen)
	DeptID    string // wirksame Abteilung der Anlage ("" = keine)
}

// constructionSnapshot: Stand aller Anlagen im Bau.
type constructionSnapshot struct {
	Infra  map[string]constructionInfo // Anlage -> Angaben
	People map[string]map[string]bool  // Projekt -> Personen (Sicht project_people)
	Lead   map[string]string           // Projekt -> Ansprechperson (verantwortlich, sonst angelegt)
	Name   map[string]string           // Projekt -> Name
}

// constructionCache: Zwischenspeicher je Server.
type constructionCache struct {
	mu   sync.Mutex
	snap *constructionSnapshot
	at   time.Time
	load func(context.Context) (*constructionSnapshot, error)
	now  func() time.Time // nur Tests; nil → time.Now
}

func (c *constructionCache) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// loadConstructionSnapshot liest alle Anlagen im Bau und ihre Projekte mit zwei Abfragen.
func (h *Handler) loadConstructionSnapshot(ctx context.Context) (*constructionSnapshot, error) {
	if h.db == nil {
		return nil, errors.New("keine Datenbank")
	}
	s := &constructionSnapshot{
		Infra:  map[string]constructionInfo{},
		People: map[string]map[string]bool{},
		Lead:   map[string]string{},
		Name:   map[string]string{},
	}
	rows, err := h.db.Query(ctx, `
		SELECT ic.infrastructure_id::text, ic.project_id::text, ic.root_id::text, COALESCE(idp.department_id::text, '')
		  FROM infrastructure_construction ic
		  LEFT JOIN infrastructure_department idp ON idp.infrastructure_id = ic.infrastructure_id`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id string
		var in constructionInfo
		if err := rows.Scan(&id, &in.ProjectID, &in.RootID, &in.DeptID); err != nil {
			rows.Close()
			return nil, err
		}
		s.Infra[id] = in
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(s.Infra) == 0 {
		return s, nil
	}
	prows, err := h.db.Query(ctx, `
		SELECT p.id::text, p.name, COALESCE(COALESCE(p.responsible_to, p.created_by)::text, ''), COALESCE(pp.user_id::text, '')
		  FROM projects p
		  LEFT JOIN project_people pp ON pp.project_id = p.id
		 WHERE p.id IN (SELECT DISTINCT project_id FROM infrastructure_construction)`)
	if err != nil {
		return nil, err
	}
	defer prows.Close()
	for prows.Next() {
		var pid, name, lead, uid string
		if err := prows.Scan(&pid, &name, &lead, &uid); err != nil {
			return nil, err
		}
		s.Name[pid] = name
		s.Lead[pid] = lead
		if s.People[pid] == nil {
			s.People[pid] = map[string]bool{}
		}
		if uid != "" {
			s.People[pid][uid] = true
		}
	}
	if err := prows.Err(); err != nil {
		return nil, err
	}
	return s, nil
}

// constructionSnap liefert den Schnappschuss, höchstens constructionTTL alt. Ladefehler mit
// früherem Stand: der frühere Stand (und eine Protokollzeile); ohne früheren Stand: Fehler.
func (h *Handler) constructionSnap(ctx context.Context) (*constructionSnapshot, error) {
	c := h.construction
	if c == nil || c.load == nil {
		return nil, errors.New("Anlagen im Bau: kein Zwischenspeicher")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	if c.snap != nil && !c.at.IsZero() && now.Sub(c.at) < constructionTTL {
		return c.snap, nil
	}
	snap, err := c.load(ctx)
	if err != nil || snap == nil {
		if err == nil {
			err = errors.New("leerer Stand")
		}
		if c.snap != nil {
			log.Error().Err(err).Msg("anlagen im bau: laden fehlgeschlagen, früherer stand gilt")
			c.at = now.Add(constructionRetry - constructionTTL) // bald neu versuchen
			return c.snap, nil
		}
		return nil, err
	}
	c.snap, c.at = snap, now
	return snap, nil
}

// forgetConstruction: der Stand gilt als abgelaufen (nach dem Schalten und Ändern von
// Mitgliedern am eigenen Server); er bleibt als Rückfall für einen Ladefehler erhalten.
func (h *Handler) forgetConstruction() {
	c := h.construction
	if c == nil {
		return
	}
	c.mu.Lock()
	c.at = time.Time{}
	c.mu.Unlock()
}

// constructionSight: was eine Person an Anlagen im Bau darf.
type constructionSight struct {
	Blocked map[string]bool   // Anlagen, die für die Person gesperrt sind
	Member  map[string]bool   // Anlagen im Bau, an deren Projekt die Person beteiligt ist
	Open    map[string]bool   // Mitglied mit „Investitionen“: keine Abteilungsgrenze
	Root    map[string]string // Anlage im Bau -> oberster Knoten im Bau
	Broken  bool              // Stand nicht ladbar: alles gesperrt
}

// Locked: ist die Anlage gesperrt? Ohne Anlage nie; bei einem Fehler jede.
func (c constructionSight) Locked(infraID string) bool {
	if infraID == "" {
		return false
	}
	return c.Broken || c.Blocked[infraID]
}

// Active: gibt es für die Person überhaupt etwas zu sperren?
func (c constructionSight) Active() bool { return c.Broken || len(c.Blocked) > 0 }

// constructionSightFrom leitet die Sicht rein aus Stand, Person und Rechteprüfung ab.
// may(perm, dept): hat die Person das Recht in der Abteilung ("" = irgendwo)?
func constructionSightFrom(snap *constructionSnapshot, uid string, may func(perm, dept string) bool) constructionSight {
	out := constructionSight{
		Blocked: map[string]bool{},
		Member:  map[string]bool{},
		Open:    map[string]bool{},
		Root:    map[string]string{},
	}
	if snap == nil {
		out.Broken = true
		return out
	}
	for id, in := range snap.Infra {
		out.Root[id] = in.RootID
		member := uid != "" && snap.People[in.ProjectID][uid]
		switch {
		case member:
			out.Member[id] = true
			if may(permInvest, in.DeptID) {
				out.Open[id] = true
			}
		case !may(permConstruction, in.DeptID):
			out.Blocked[id] = true
		}
	}
	return out
}

// constructionSightFor: Sicht einer Person; jeder Fehler sperrt.
func (h *Handler) constructionSightFor(ctx context.Context, uid, role string) constructionSight {
	snap, err := h.constructionSnap(ctx)
	if err != nil {
		log.Error().Err(err).Msg("anlagen im bau: stand nicht verfügbar, alles gesperrt")
		return constructionSight{Broken: true}
	}
	may := func(perm, dept string) bool {
		if h.rbac == nil || uid == "" {
			return false
		}
		var depts []string
		if dept != "" {
			depts = []string{dept}
		}
		return h.rbac.HasPermissionInDepartment(uid, role, perm, depts)
	}
	return constructionSightFrom(snap, uid, may)
}

// constructionSight: Sicht der angemeldeten Person; ohne Person ist alles im Bau gesperrt.
func (h *Handler) constructionSight(r *http.Request) constructionSight {
	u := getUser(r)
	if u == nil || u.ID == "" {
		return h.constructionSightFor(r.Context(), "", "")
	}
	return h.constructionSightFor(r.Context(), u.ID, string(u.Role))
}
