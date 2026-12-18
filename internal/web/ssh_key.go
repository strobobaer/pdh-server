package web

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Schlüssel für den SSH-Zugang (Karte „SSH-Zugang über Cloudflare“, Abschnitt „Schlüssel für den SSH-Zugang“).
// Entwurf docs/superpowers/specs/2026-12-18-ssh-schluessel-design.md.
//
// Das PDH erzeugt oder übernimmt einen Schlüssel für das Dienstkonto des Servers (Benutzer der Einheit pdh).
// Geschrieben wird nur vom Update-Agenten (authorized_keys, mit Sicherung); das PDH selbst fasst keine Datei an.
//   - Gespeichert wird nur der ÖFFENTLICHE Teil samt Fingerabdruck (app_settings). Ein privater Schlüssel entsteht nur
//     beim Erzeugen, steht genau einmal in der Antwort und nirgends sonst (nicht in der Datenbank, nicht im Protokoll,
//     nicht im Verlauf, nie in einer Benachrichtigung).
//   - Erzeugen, Übernehmen und Entfernen verlangen dieselben Rechte wie das Schalten der Karte (system.ssh und
//     Cloudflare verwalten, beide überall) und das Kennwort der Person – ein Schlüssel ist ein Zugang zum Server.
//   - Am Spiegel und in der Wartung wird nichts geschrieben.

const (
	sshKPFP   = "ssh.key.fp"      // Fingerabdruck des gemerkten Schlüssels (SHA256:…)
	sshKPPub  = "ssh.key.pub"     // öffentliche Zeile
	sshKPAt   = "ssh.key.at"      // RFC 3339
	sshKPBy   = "ssh.key.by"      // Benutzerkennung
	sshKPHow  = "ssh.key.how"     // generate | adopt
	sshKPAcct = "ssh.key.account" // Konto, dem er gehört
)

var sshKeyWebMu sync.Mutex // Erzeugen, Übernehmen und Entfernen nacheinander (Datei und gemerkter Stand)

type sshAgentKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"`
	Comment     string `json:"comment"`
	Managed     bool   `json:"managed"`
	Public      string `json:"public"`
}

type sshAgentKeyState struct {
	Available bool          `json:"available"`
	Reason    string        `json:"reason"`
	Account   string        `json:"account"`
	File      string        `json:"file"`
	Keys      []sshAgentKey `json:"keys"`
	Others    int           `json:"others"`
}

type sshAgentKeyRes struct {
	Added       bool   `json:"added"`
	Removed     bool   `json:"removed"`
	Already     bool   `json:"already"`
	Fingerprint string `json:"fingerprint"`
	Type        string `json:"type"`
	Public      string `json:"public"`
	Account     string `json:"account"`
	Private     string `json:"private"`
	Backup      string `json:"backup"`
}

// sshKeyCall: Anfrage an den Update-Agenten (Tests: sshKeyHook).
func (h *Handler) sshKeyCall(ctx context.Context, method, p string, body any) (int, []byte, error) {
	if h.sshKeyHook != nil {
		return h.sshKeyHook(ctx, method, p, body)
	}
	return h.agentRaw(ctx, method, p, body)
}

func (h *Handler) sshKeyState(ctx context.Context) (*sshAgentKeyState, error) {
	code, body, err := h.sshKeyCall(ctx, http.MethodGet, "/v1/ssh/key", nil)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent ist zu alt für diese Funktion – bitte das PDH aktualisieren."))
	}
	var st sshAgentKeyState
	if code != http.StatusOK || json.Unmarshal(body, &st) != nil {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent hat keinen lesbaren Schlüsselstand geliefert."))
	}
	return &st, nil
}

// sshKeyPost: schreibender Aufruf; ein Fehler trägt den Satz des Agenten.
func (h *Handler) sshKeyPost(ctx context.Context, p string, body any) (*sshAgentKeyRes, error) {
	code, data, err := h.sshKeyCall(ctx, http.MethodPost, p, body)
	if err != nil {
		return nil, err
	}
	if code == http.StatusNotFound {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent ist zu alt für diese Funktion – bitte das PDH aktualisieren."))
	}
	if code != http.StatusOK {
		var e struct {
			Reason string `json:"reason"`
		}
		_ = json.Unmarshal(data, &e)
		return nil, errors.New(firstNonEmpty(e.Reason, tr(ctxLang(ctx), "Der Update-Agent hat die Anfrage abgelehnt (HTTP %d).", code)))
	}
	var res sshAgentKeyRes
	if json.Unmarshal(data, &res) != nil {
		return nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent hat keine lesbare Antwort geliefert."))
	}
	return &res, nil
}

// ── Anzeige ─────────────────────────────────────────────────────────────────

type sshKeyRow struct {
	Type, Fingerprint, Comment string
	Current                    bool
}

type sshKeyView struct {
	Admin, CanWrite, CanGenerate bool
	State, StateText, StateKind  string // none | ok | deviating | unavailable
	Account, File                string
	Public, Fingerprint, KeyType string // nur für Berechtigte
	By, At, How                  string
	Others                       int
	Managed                      []sshKeyRow
	Warns                        []sshLine
	Private, PrivateName         string // nur in der Antwort auf „Erzeugen“
	PrivateCmd                   string
}

// sshKeyViewFor stellt den Abschnitt zusammen (ändert nichts). st: sshd-Stand, wenn lesbar.
func (h *Handler) sshKeyViewFor(ctx context.Context, v *sshView, st *sshdState) *sshKeyView {
	lang := v.Lang
	kv := &sshKeyView{Admin: v.CanAct, StateKind: "info"}
	kv.CanWrite = v.CanAct && !v.Mirror && !h.MaintLocked()
	rec := h.sshGet(ctx, sshKPFP)
	state, err := h.sshKeyState(ctx)
	switch {
	case err != nil:
		kv.State, kv.StateKind = "unavailable", "err"
		kv.StateText = tr(lang, "Der Schlüsselstand ist nicht lesbar: %s", err.Error())
		kv.CanWrite = false
		return kv
	case !state.Available:
		kv.State = "unavailable"
		kv.StateText = firstNonEmpty(state.Reason, tr(lang, "Auf diesem Server lässt sich hier kein Schlüssel verwalten."))
		kv.CanWrite = false
		return kv
	}
	kv.Account, kv.File, kv.Others = state.Account, state.File, state.Others
	recPresent, otherManaged := false, 0
	for _, k := range state.Keys {
		if !k.Managed {
			continue
		}
		cur := rec != "" && k.Fingerprint == rec
		if cur {
			recPresent = true
		} else {
			otherManaged++
		}
		kv.Managed = append(kv.Managed, sshKeyRow{Type: k.Type, Fingerprint: k.Fingerprint, Comment: k.Comment, Current: cur})
	}
	kv.CanGenerate = len(kv.Managed) == 0
	switch {
	case recPresent && otherManaged == 0:
		kv.State, kv.StateKind = "ok", "ok"
		kv.StateText = tr(lang, "Schlüssel übernommen: Er steht in der authorized_keys des Kontos %s.", kv.Account)
	case rec != "" && !recPresent:
		kv.State, kv.StateKind = "deviating", "warn"
		kv.StateText = tr(lang, "Abweichung: Der gemerkte Schlüssel steht nicht mehr in der authorized_keys des Kontos %s (von Hand entfernt oder geändert).", kv.Account)
	case rec != "":
		kv.State, kv.StateKind = "deviating", "warn"
		kv.StateText = tr(lang, "Abweichung: Neben dem gemerkten Schlüssel steht noch ein weiterer vom PDH gekennzeichneter in der authorized_keys des Kontos %s.", kv.Account)
	case len(kv.Managed) > 0:
		kv.State, kv.StateKind = "deviating", "warn"
		kv.StateText = tr(lang, "Abweichung: In der authorized_keys des Kontos %s steht ein vom PDH gekennzeichneter Schlüssel, den das PDH nicht kennt.", kv.Account)
	default:
		kv.State = "none"
		kv.StateText = tr(lang, "Noch kein Schlüssel übernommen. Erzeuge einen oder trage einen vorhandenen öffentlichen Schlüssel ein.")
	}
	if v.CanAct {
		if recPresent {
			kv.Fingerprint, kv.Public = rec, h.sshGet(ctx, sshKPPub)
			for _, k := range state.Keys {
				if k.Fingerprint == rec {
					kv.KeyType = k.Type
					kv.Public = firstNonEmpty(k.Public, kv.Public)
				}
			}
			kv.By = h.sshWhoName(ctx, h.sshGet(ctx, sshKPBy))
			kv.At = sshShowTime(h.sshGet(ctx, sshKPAt), "02.01.2006 15:04")
			if h.sshGet(ctx, sshKPHow) == "generate" {
				kv.How = tr(lang, "vom PDH erzeugt")
			} else {
				kv.How = tr(lang, "eingetragen")
			}
		}
		if st != nil {
			if st.PubkeyAuth != nil && !*st.PubkeyAuth {
				kv.Warns = append(kv.Warns, sshLine{"warn", "ti-alert-triangle", tr(lang, "Der sshd nimmt keine Schlüssel an (PubkeyAuthentication no). Ein übernommener Schlüssel hilft erst, wenn das geändert ist.")})
			}
			if len(st.KeyFiles) > 0 && !sshKeyFileDefault(st.KeyFiles) {
				kv.Warns = append(kv.Warns, sshLine{"warn", "ti-alert-triangle", tr(lang, "Der sshd liest Schlüssel nicht aus .ssh/authorized_keys, sondern aus: %s. Der übernommene Schlüssel wirkt dort nicht.", strings.Join(st.KeyFiles, " "))})
			}
		}
		if kv.State == "ok" {
			kv.Warns = append(kv.Warns, sshLine{"info", "ti-info-circle", tr(lang, "Teste die Anmeldung mit dem Schlüssel, bevor du die Kennwortanmeldung abschaltest.")})
		}
	}
	return kv
}

// sshKeyFileDefault: der sshd liest die übliche Datei im Heimverzeichnis.
func sshKeyFileDefault(files []string) bool {
	for _, f := range files {
		f = strings.TrimSpace(f)
		if f == ".ssh/authorized_keys" || f == "%h/.ssh/authorized_keys" || f == "/home/%u/.ssh/authorized_keys" || (strings.HasSuffix(f, "/.ssh/authorized_keys") && strings.Contains(f, "%")) {
			return true
		}
	}
	return false
}

// ── Schreibwege ─────────────────────────────────────────────────────────────

// sshKeyGuard: gemeinsame Vorprüfung der Schreibwege. false → schon beantwortet.
func (h *Handler) sshKeyGuard(w http.ResponseWriter, r *http.Request) bool {
	if !h.sshMayWrite(w, r) || h.sshAtMirror(w, r) {
		return false
	}
	lang := h.requestLang(r)
	if h.MaintLocked() {
		h.sshRender(w, r, tr(lang, "Während der Wartung lässt sich nichts schalten."), "error", false)
		return false
	}
	_ = r.ParseForm()
	if err := h.sshPasswordCheck(r); err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return false
	}
	return true
}

// sshKeyRemember merkt den öffentlichen Teil. Ein Fehler wird gemeldet, ändert aber nichts am Schlüssel selbst.
func (h *Handler) sshKeyRemember(ctx context.Context, byID, how string, res *sshAgentKeyRes) error {
	return h.sshSetAll(ctx, sshKPFP, res.Fingerprint, sshKPPub, res.Public, sshKPAt, h.sshNow().UTC().Format(time.RFC3339),
		sshKPBy, byID, sshKPHow, how, sshKPAcct, res.Account)
}

func (h *Handler) sshKeyAnnounce(ctx context.Context, byName, what string, res *sshAgentKeyRes) {
	// Nie der private Teil: nur Beschreibung, Konto und Fingerabdruck (öffentlich).
	h.sshLog(ctx, byName, what+" ("+res.Account+", "+res.Fingerprint+")")
	h.sshSend(ctx, "**SSH-Schlüssel** von "+byName+": "+what+" – Konto "+res.Account+", Fingerabdruck "+res.Fingerprint+". Wer den Schlüssel besitzt, kann sich am Server anmelden. Prüfen: Server-Einstellungen › Cloudflare-Tunnel › SSH-Zugang.")
}

// renderKeyReply: Karte mit Hinweis; private (nur beim Erzeugen) steht nur in dieser einen Antwort.
func (h *Handler) sshKeyRender(w http.ResponseWriter, r *http.Request, notice, kind, private string) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	v := h.sshViewFor(ctx, r, false)
	v.Notice, v.NoticeKind = notice, kind
	if private != "" && v.Key != nil {
		v.Key.Private = private
		v.Key.PrivateName = "pdh_ed25519"
		acct := firstNonEmpty(v.Key.Account, "<konto>")
		v.Key.PrivateCmd = "chmod 600 pdh_ed25519\nssh -i pdh_ed25519 " + acct + "@<" + tr(v.Lang, "Server") + ">"
	}
	if private != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	h.renderFragment(w, "ssh-card", v)
}

// SSHKeyGenerateWeb: POST /admin/server-config/ssh/key/generate (label, password)
func (h *Handler) SSHKeyGenerateWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshKeyGuard(w, r) {
		return
	}
	sshKeyWebMu.Lock()
	defer sshKeyWebMu.Unlock()
	lang := h.requestLang(r)
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), langCtxKey{}, lang), 60*time.Second)
	defer cancel()
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/generate", map[string]string{"label": strings.TrimSpace(r.FormValue("label"))})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	notice := tr(lang, "Schlüssel erzeugt und übernommen.")
	if err := h.sshKeyRemember(context.WithoutCancel(ctx), getUser(r).ID, "generate", res); err != nil {
		// Der Schlüssel steht schon in der Datei – der private Teil muss trotzdem angezeigt werden.
		notice += " " + tr(lang, "Der Stand ließ sich nicht merken (%s); die Karte zeigt ihn als Abweichung.", err.Error())
	}
	h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), "Schlüssel erzeugt und übernommen", res)
	priv := res.Private
	res.Private = ""
	h.sshKeyRender(w, r, notice, "warn", priv)
}

// SSHKeyAdoptWeb: POST /admin/server-config/ssh/key/adopt (public, label, password)
func (h *Handler) SSHKeyAdoptWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshKeyGuard(w, r) {
		return
	}
	sshKeyWebMu.Lock()
	defer sshKeyWebMu.Unlock()
	lang := h.requestLang(r)
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), langCtxKey{}, lang), 60*time.Second)
	defer cancel()
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/adopt", map[string]string{"public": r.FormValue("public"), "label": strings.TrimSpace(r.FormValue("label"))})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	notice := tr(lang, "Schlüssel übernommen.")
	if res.Already {
		notice = tr(lang, "Dieser Schlüssel stand schon in der authorized_keys – nichts doppelt eingetragen.")
	}
	if err := h.sshKeyRemember(context.WithoutCancel(ctx), getUser(r).ID, "adopt", res); err != nil {
		notice += " " + tr(lang, "Der Stand ließ sich nicht merken (%s); die Karte zeigt ihn als Abweichung.", err.Error())
	}
	if res.Added {
		h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), "Schlüssel übernommen", res)
	}
	h.sshKeyRender(w, r, notice, "ok", "")
}

// SSHKeyRemoveWeb: POST /admin/server-config/ssh/key/remove (fingerprint, password)
func (h *Handler) SSHKeyRemoveWeb(w http.ResponseWriter, r *http.Request) {
	if !h.sshKeyGuard(w, r) {
		return
	}
	sshKeyWebMu.Lock()
	defer sshKeyWebMu.Unlock()
	lang := h.requestLang(r)
	ctx, cancel := context.WithTimeout(context.WithValue(r.Context(), langCtxKey{}, lang), 60*time.Second)
	defer cancel()
	fp := strings.TrimSpace(r.FormValue("fingerprint"))
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/remove", map[string]string{"fingerprint": fp})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	if !res.Removed {
		h.sshRender(w, r, tr(lang, "Dieser Schlüssel ist nicht (mehr) als vom PDH gekennzeichnet in der Datei – nichts entfernt."), "warn", false)
		return
	}
	if h.sshGet(ctx, sshKPFP) == fp {
		_ = h.sshSetAll(context.WithoutCancel(ctx), sshKPFP, "", sshKPPub, "", sshKPAt, "", sshKPBy, "", sshKPHow, "", sshKPAcct, "")
	}
	h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), "Schlüssel entfernt", res)
	h.sshKeyRender(w, r, tr(lang, "Schlüssel entfernt. Die Datei bleibt sonst unverändert; eine Sicherung liegt neben ihr."), "ok", "")
}
