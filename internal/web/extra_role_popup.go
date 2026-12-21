package web

// Kennwortabfrage als Popup für den Zusatz-Administrator (0.82.306, Entwurf Zusatzrolle).
//
// Statt der Weiterleitung auf /abteilung/freigeben antwortet die Abteilungsgrenze (admin_home_gate.go) einer Person mit der
// Zusatzrolle „Administrator“ mit der Abfrage selbst:
//   - htmx- und andere Hintergrundaufrufe: 403 mit Kopfzeile X-PDH-Unlock und JSON (Texte schon übersetzt); das Skript
//     web/static/ui/pdh-unlock.js öffnet das Popup und wiederholt nach der Freigabe denselben Aufruf.
//   - Seitenaufrufe und gewöhnliche Formulare: 403 mit der Seite „Abteilung freigeben“, über der das Popup aufgeht (Daten im
//     Block pdh-unlock-data); nach der Freigabe lädt das Skript die Adresse neu bzw. schickt das Formular noch einmal ab
//     (nur gewöhnliche Formularfelder, nie Kennwortfelder). Ohne Skript bleibt das Formular der Seite.
//
// Das Kennwort wird immer vom Server geprüft (checkPersonPassword); die Freigabe ist dieselbe wie auf /abteilung/freigeben
// (15 Minuten je Abteilung und Sitzung, adminHomeGrant).

import (
	"encoding/json"
	"mime"
	"net/http"
	"net/url"
	"strings"

	"pdh/internal/core/users"
)

// extraPopup: Daten des Popups (alle Texte vom Server übersetzt).
type extraPopup struct {
	Dept     string       `json:"dept"`
	DeptName string       `json:"deptName"`
	Title    string       `json:"title"`
	Text     string       `json:"text"`
	Note     string       `json:"note"`
	Label    string       `json:"label"`
	Submit   string       `json:"submit"`
	Cancel   string       `json:"cancel"`
	Wrong    string       `json:"wrong"`
	Next     string       `json:"next,omitempty"`
	Replay   *extraReplay `json:"replay,omitempty"`
}

// extraReplay: ein gewöhnliches Formular, das nach der Freigabe noch einmal abgeschickt wird.
type extraReplay struct {
	Action string      `json:"action"`
	Fields [][2]string `json:"fields"`
}

type extraPopupResp struct {
	Success     bool       `json:"success"`
	Error       string     `json:"error"`
	NeedsUnlock bool       `json:"needs_unlock"`
	Popup       extraPopup `json:"popup"`
}

const extraReplayMaxFields = 200

func (h *Handler) extraPopupData(r *http.Request, dept string) extraPopup {
	lang := h.requestLang(r)
	name := ""
	if h.db != nil {
		_ = h.db.QueryRow(r.Context(), `SELECT name FROM departments WHERE id = $1::uuid`, dept).Scan(&name)
	}
	return extraPopup{
		Dept: dept, DeptName: name,
		Title:  tr(lang, "Abteilung freigeben"),
		Text:   tr(lang, "Dieser Eintrag gehört zur Abteilung") + " " + name + ". " + tr(lang, "Dort bist du nicht Stammadministrator."),
		Note:   tr(lang, "Gib zur Bestätigung dein Kennwort ein. Danach gilt die Freigabe für diese Abteilung 15 Minuten in dieser Sitzung und deine Aktion läuft weiter."),
		Label:  tr(lang, "Kennwort"),
		Submit: tr(lang, "Freigeben"), Cancel: tr(lang, "Abbrechen"),
		Wrong: tr(lang, "Das Kennwort stimmt nicht."),
	}
}

// extraWantsPage: ist es der Aufruf einer Seite oder ein gewöhnliches Formular (Browser-Navigation)?
func extraWantsPage(r *http.Request) bool {
	if r.Header.Get("HX-Request") != "" || r.Header.Get("X-Requested-With") != "" {
		return false
	}
	return strings.Contains(r.Header.Get("Accept"), "text/html")
}

// extraUnlockPopup beantwortet eine Anfrage, die eine fremde Abteilung berührt (dept = die erste nicht freigegebene).
func (h *Handler) extraUnlockPopup(w http.ResponseWriter, r *http.Request, dept string) {
	p := h.extraPopupData(r, dept)
	msg := tr(h.requestLang(r), msgAdminHomeNeed)
	w.Header().Set("X-PDH-Unlock", dept)
	if !extraWantsPage(r) {
		b, _ := json.Marshal(extraPopupResp{Error: msg, NeedsUnlock: true, Popup: p})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write(b)
		return
	}
	next := "/"
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		next = adminHomeNextSafe(r.URL.RequestURI())
	} else {
		if ref, err := url.Parse(r.Header.Get("Referer")); err == nil && ref.Host == r.Host {
			next = adminHomeNextSafe(ref.RequestURI())
		}
		if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt == "application/x-www-form-urlencoded" {
			if err := r.ParseForm(); err == nil {
				rp := &extraReplay{Action: adminHomeNextSafe(r.URL.RequestURI())}
				for k, vs := range r.PostForm {
					if strings.Contains(strings.ToLower(k), "pass") || strings.Contains(strings.ToLower(k), "kennwort") {
						continue
					}
					for _, v := range vs {
						rp.Fields = append(rp.Fields, [2]string{k, v})
					}
				}
				if len(rp.Fields) <= extraReplayMaxFields && rp.Action != "/" {
					p.Replay = rp
				}
			}
		}
	}
	p.Next = next
	d := AdminHomeData{BaseData: h.baseData(r, "dept-unlock", "Abteilung freigeben", "Abteilung freigeben"), Dept: dept, DeptName: p.DeptName, Next: next, Popup: &p}
	w.Header().Set("Cache-Control", "no-store")
	setErrHead(w, msg)
	w.WriteHeader(http.StatusForbidden)
	h.render(w, "abteilung_freigeben", d)
}

// adminHomeUnlockPopup: POST /abteilung/freigeben mit popup=1 – Kennwort prüfen, Abteilung freigeben, Antwort als JSON.
func (h *Handler) adminHomeUnlockPopup(w http.ResponseWriter, r *http.Request, u *users.User, fp string) {
	out := func(status int, ok bool, msg string) {
		b, _ := json.Marshal(map[string]any{"ok": ok, "error": msg})
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_, _ = w.Write(b)
	}
	if r.Method != http.MethodPost {
		out(http.StatusMethodNotAllowed, false, "")
		return
	}
	dept := strings.ToLower(r.FormValue("dept"))
	if !adminHomeDeptRe.MatchString(dept) {
		out(http.StatusBadRequest, false, tr(h.requestLang(r), "Abteilung unbekannt"))
		return
	}
	var name string
	if h.db.QueryRow(r.Context(), `SELECT name FROM departments WHERE id = $1::uuid`, dept).Scan(&name) != nil {
		out(http.StatusNotFound, false, tr(h.requestLang(r), "Abteilung unbekannt"))
		return
	}
	pw := r.FormValue("password")
	res := h.checkPersonPassword(r, u, pw, "abteilung-freigeben", nil)
	if pw != "" && res.OK {
		authLog(r, true, adminHomeMethod, "", u.ID, strings.TrimSpace(u.FirstName+" "+u.LastName), "")
		adminHomeGrant(u.ID, fp, dept)
		out(http.StatusOK, true, "")
		return
	}
	out(http.StatusForbidden, false, firstNonEmpty(res.Msg, tr(h.requestLang(r), "Das Kennwort stimmt nicht.")))
}
