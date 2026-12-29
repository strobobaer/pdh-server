package web

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"pdh/internal/core/sshnode"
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
	Restricted  bool   `json:"restricted"`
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
	Restricted  bool   `json:"restricted"`
	Managed     bool   `json:"managed"`
}

// sshKeyCall: Anfrage an den Update-Agenten (Tests: sshKeyHook). Ein Übertragungsfehler enthält Adresse und
// Interna des Agenten – er kommt ins Protokoll, der Anwender bekommt einen allgemeinen Satz.
func (h *Handler) sshKeyCall(ctx context.Context, method, p string, body any) (int, []byte, error) {
	var (
		code int
		data []byte
		err  error
	)
	if h.sshKeyHook != nil {
		code, data, err = h.sshKeyHook(ctx, method, p, body)
	} else {
		code, data, err = h.agentRaw(ctx, method, p, body)
	}
	if err != nil {
		log.Printf("ssh-key: Update-Agent %s %s: %v", method, p, err)
		return 0, nil, errors.New(tr(ctxLang(ctx), "Der Update-Agent ist nicht erreichbar."))
	}
	return code, data, nil
}

// sshKeyMayWrite: Schlüssel anlegen, übernehmen und entfernen – ein Schlüssel ist ein Zugang zum Server, deshalb
// zusätzlich das Recht für das Terminal zum Linux-Host (entspricht root, nur überall, nie Systembenutzer).
func (h *Handler) sshKeyMayWrite(r *http.Request) bool {
	u := getUser(r)
	return h.sshMayAct(r) && u != nil && u.ID != "" && !u.IsSystemUser && h.hasPermEverywhere(r, permHostTerminal)
}

// sshTrunc kürzt nach Zeichen, nie mitten in einem Zeichen.
func sshTrunc(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n])
	}
	return s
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
	Current, Restricted        bool
}

type sshKeyView struct {
	Admin, CanWrite, CanGenerate bool
	NeedTerminalRight            bool // darf die Schlüssel sehen, aber nicht ändern (Recht fürs Linux-Terminal fehlt)
	MirrorWarn                   bool // Spiegel mit PDH-Schlüssel: nichts änderbar, Hinweis zum Entfernen
	Cluster                      bool // Verbund: der Schlüssel gilt nur für den Server, auf dem er eingetragen wird
	PDHKey                       bool // es steht ein vom PDH gekennzeichneter Schlüssel in der Datei
	State, StateText, StateKind  string // none | ok | deviating | unavailable
	Account, File                string
	Public, Fingerprint, KeyType string // nur für Berechtigte
	By, At, How                  string
	Others                       int
	Managed                      []sshKeyRow
	PeerName                     string      // Verbund: der andere Server
	PeerManaged                  []sshKeyRow // PDH-Schlüssel, die nur dort stehen
	CanBoth                      bool        // gemerkter Schlüssel fehlt an einem Server: „An beiden Servern eintragen“
	Orders                       []sshLine   // was am anderen Server noch aussteht
	Cmds                         []sshCmd    // Befehle zum Entfernen von Hand
	Warns                        []sshLine
	Private, PrivateName         string // nur in der Antwort auf „Erzeugen“
	PrivateCmd                   string
}

// sshKeyViewFor stellt den Abschnitt zusammen (ändert nichts). st: sshd-Stand, wenn lesbar.
func (h *Handler) sshKeyViewFor(ctx context.Context, v *sshView, st *sshdState) *sshKeyView {
	lang := v.Lang
	kv := &sshKeyView{Admin: v.CanAct, StateKind: "info"}
	kv.CanWrite = v.KeyWrite && !v.Mirror && !h.MaintLocked()
	kv.NeedTerminalRight = v.CanAct && !v.KeyWrite
	kv.Cluster = v.Cluster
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
		kv.StateText = tr(lang, "Auf diesem Server lässt sich hier kein Schlüssel verwalten.")
		if v.CanAct {
			kv.StateText = firstNonEmpty(state.Reason, kv.StateText)
		}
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
		kv.Managed = append(kv.Managed, sshKeyRow{Type: k.Type, Fingerprint: k.Fingerprint, Comment: k.Comment, Current: cur, Restricted: k.Restricted})
	}
	kv.PDHKey = len(kv.Managed) > 0
	kv.MirrorWarn = v.Mirror && v.CanAct && kv.PDHKey
	kv.CanGenerate = len(kv.Managed) == 0
	peer := sshPeer(v.ha.St)
	var peerSSH *sshnode.Info
	if peer != nil {
		kv.PeerName = peer.ID
		if peer.Seen && peer.SSH != nil && peer.SSH.KeysOK {
			peerSSH = peer.SSH
		}
	}
	_, atPeer := peerSSH.Find(rec)
	switch {
	case recPresent && otherManaged == 0:
		kv.State, kv.StateKind = "ok", "ok"
		kv.StateText = tr(lang, "Schlüssel übernommen: Er steht in der authorized_keys des Kontos %s.", kv.Account)
	case rec != "" && !recPresent && v.Cluster:
		kv.State, kv.StateKind = "deviating", "warn"
		switch {
		case peerSSH == nil:
			kv.StateText = tr(lang, "Der gemerkte Schlüssel ist hier noch nicht eingetragen; ob er am anderen Server steht, ist nicht bekannt.")
		case atPeer:
			kv.StateText = tr(lang, "Am anderen Server (%s) eingetragen, hier noch nicht.", kv.PeerName)
		default:
			kv.StateText = tr(lang, "Der gemerkte Schlüssel steht an keinem der beiden Server.")
		}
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
	if !v.CanAct {
		// Wer nur lesen darf, erfährt weder Konto noch Abweichung.
		kv.StateKind = "info"
		if kv.State == "ok" {
			kv.StateText = tr(lang, "Ein Schlüssel für den SSH-Zugang ist eingerichtet.")
		} else if kv.State == "none" {
			kv.StateText = tr(lang, "Es ist noch kein Schlüssel für den SSH-Zugang eingerichtet.")
		} else {
			kv.StateText = tr(lang, "Der Stand der Schlüssel ist bei der Administration einsehbar.")
		}
	}
	if v.CanAct && v.Cluster && !v.Mirror {
		if peerSSH != nil {
			for _, k := range peerSSH.Keys {
				if !k.Managed || slices.ContainsFunc(kv.Managed, func(m sshKeyRow) bool { return m.Fingerprint == k.FP }) {
					continue
				}
				kv.PeerManaged = append(kv.PeerManaged, sshKeyRow{Type: k.Type, Fingerprint: k.FP, Comment: k.Comment, Current: k.FP == rec, Restricted: k.Restricted})
			}
			kv.CanGenerate = kv.CanGenerate && len(kv.PeerManaged) == 0
		}
		pub, _ := sshPubSplit(h.sshGet(ctx, sshKPPub))
		kv.CanBoth = kv.CanWrite && rec != "" && pub != "" && v.ha.Sure() && (!recPresent || (peerSSH != nil && !atPeer))
		kv.Orders, kv.Cmds = sshOrderLines(lang, h.sshOrders(ctx), v.ha.St.Self, peer)
	}
	if v.CanAct {
		if kv.PDHKey {
			// Dauerhafter Hinweis, solange ein PDH-Schlüssel steht.
			restricted := true
			for _, m := range kv.Managed {
				restricted = restricted && m.Restricted
			}
			if restricted {
				kv.Warns = append(kv.Warns, sshLine{"info", "ti-info-circle", tr(lang, "Der Schlüssel gilt nur für Verbindungen, die vom Server selbst kommen (Loopback 127.0.0.1 und ::1, so kommt der Cloudflare-Tunnel an) – das gilt allerdings für jeden Prozess auf diesem Server. Agent- und X11-Weiterleitung sind gesperrt. Wer den privaten Teil besitzt, kann sich damit am Server anmelden – entferne den Schlüssel, wenn er nicht mehr gebraucht wird.")})
			} else {
				kv.Warns = append(kv.Warns, sshLine{"warn", "ti-alert-triangle", tr(lang, "Der Schlüssel gilt auch für direkte Verbindungen im Firmennetz, nicht nur vom Server selbst. Agent- und X11-Weiterleitung sind gesperrt. Wer den privaten Teil besitzt, kann sich damit am Server anmelden – entferne den Schlüssel, wenn er nicht mehr gebraucht wird.")})
			}
		}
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

// sshKeyForget vergisst den gemerkten Schlüssel, wenn es dieser ist.
func (h *Handler) sshKeyForget(ctx context.Context, fp string) {
	if h.sshGet(ctx, sshKPFP) == fp {
		_ = h.sshSetAll(context.WithoutCancel(ctx), sshKPFP, "", sshKPPub, "", sshKPAt, "", sshKPBy, "", sshKPHow, "", sshKPAcct, "")
	}
}

// ── Schreibwege ─────────────────────────────────────────────────────────────

// sshKeyGuard: gemeinsame Vorprüfung der Schreibwege. false → schon beantwortet.
func (h *Handler) sshKeyGuard(w http.ResponseWriter, r *http.Request) bool {
	if !h.sshMayWrite(w, r) {
		return false
	}
	if !h.sshKeyMayWrite(r) {
		h.sshForbidden(w, r)
		return false
	}
	if h.sshAtMirror(w, r) {
		return false
	}
	lang := h.requestLang(r)
	if h.MaintLocked() {
		h.sshRender(w, r, tr(lang, "Während der Wartung lässt sich nichts schalten."), "error", false)
		return false
	}
	_ = r.ParseForm()
	if err := h.sshKeyPasswordCheck(r); err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return false
	}
	return true
}

// sshKeyPasswordCheck: wie sshPasswordCheck, mit Sätzen, die zur Schlüssel-Aktion passen.
func (h *Handler) sshKeyPasswordCheck(r *http.Request) error {
	lang := h.requestLang(r)
	cur, err := h.userByID(r.Context(), getUser(r).ID)
	if err != nil || cur == nil || cur.PasswordHash == "" {
		return errors.New(tr(lang, "Für dein Konto ist kein Kennwort hinterlegt – für Schlüssel am Server brauchst du eines."))
	}
	pw := r.PostFormValue("password")
	if pw == "" {
		return errors.New(tr(lang, "Bitte gib zur Bestätigung dein Kennwort ein (nötig für Schlüssel am Server)."))
	}
	if out := h.checkCurrentPassword(r, cur, pw); !out.OK {
		return errors.New(out.Text(lang))
	}
	return nil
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
func (h *Handler) sshKeyRender(w http.ResponseWriter, r *http.Request, notice, kind, private string, restricted bool, mods ...func(*sshKeyView)) {
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	v := h.sshViewFor(ctx, r, false)
	v.Notice, v.NoticeKind = notice, kind
	for _, m := range mods {
		if v.Key != nil {
			m(v.Key)
		}
	}
	if private != "" && v.Key != nil {
		v.Key.Private = private
		v.Key.PrivateName = "pdh_ed25519"
		acct := firstNonEmpty(v.Key.Account, "<konto>")
		// Der Schlüssel gilt (ohne „direkt“) nur über den Tunnel: Anmeldung über cloudflared (Zeilen für ~/.ssh/config
		// und die Anmeldung stehen oberhalb in der Karte), sonst normales ssh im Firmennetz.
		if restricted {
			host := firstNonEmpty(v.Host, "<ssh.firma.de>")
			v.Key.PrivateCmd = "chmod 600 pdh_ed25519\ncloudflared access login https://" + host + "\nssh -i pdh_ed25519 -o ProxyCommand=\"cloudflared access ssh --hostname %h\" " + acct + "@" + host
		} else {
			v.Key.PrivateCmd = "chmod 600 pdh_ed25519\nssh -i pdh_ed25519 " + acct + "@<" + tr(v.Lang, "Server") + ">"
		}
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
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/generate", map[string]any{"label": sshTrunc(strings.TrimSpace(r.FormValue("label")), 40), "direct": r.FormValue("direct") == "on"})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	notice := tr(lang, "Schlüssel erzeugt und übernommen.")
	if err := h.sshKeyRemember(context.WithoutCancel(ctx), getUser(r).ID, "generate", res); err != nil {
		// Der Schlüssel steht schon in der Datei – der private Teil muss trotzdem angezeigt werden.
		notice += " " + tr(lang, "Der Stand ließ sich nicht merken (%s); die Karte zeigt ihn als Abweichung.", err.Error())
	}
	note, _ := h.sshKeyToPeer(ctx, lang, cfdByName(r), res)
	notice = strings.TrimSpace(notice + " " + note)
	h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), sshKeyWhat("Schlüssel erzeugt und übernommen", note), res)
	priv := res.Private
	res.Private = ""
	h.sshKeyRender(w, r, notice, "warn", priv, res.Restricted)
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
	public, label, direct := r.FormValue("public"), sshTrunc(strings.TrimSpace(r.FormValue("label")), 40), r.FormValue("direct") == "on"
	both := r.FormValue("both") == "1" // „An beiden Servern eintragen“: der gemerkte Schlüssel, nie eine Angabe aus dem Formular
	if both {
		public, label = sshPubSplit(h.sshGet(ctx, sshKPPub))
		direct = h.sshKeyDirect(ctx, h.sshGet(ctx, sshKPFP))
		if public == "" {
			h.sshRender(w, r, tr(lang, "Es ist kein Schlüssel gemerkt."), "error", false)
			return
		}
		if _, fp, ok := sshnode.PublicFP(public); !ok || fp != h.sshGet(ctx, sshKPFP) {
			h.sshRender(w, r, tr(lang, "Der gemerkte Schlüssel passt nicht zum gemerkten Fingerabdruck. Es wurde nichts eingetragen – bitte den Schlüssel neu übernehmen."), "error", false)
			return
		}
	}
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/adopt", map[string]any{"public": public, "label": label, "direct": direct})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	if res.Already && !res.Managed {
		// Die Zeile steht schon ohne PDH-Kennzeichnung (und ohne Einschränkung) in der Datei: nichts geändert, nicht als
		// PDH-Schlüssel gemerkt – sonst gälte er als „vom PDH“ und ließe sich über die Karte entfernen.
		h.sshKeyRender(w, r, tr(lang, "Dieser Schlüssel steht schon ohne PDH-Kennzeichnung in der authorized_keys. Es wurde nichts geändert, die Einschränkung auf den Cloudflare-Tunnel ist nicht gesetzt. Soll sie gelten, entferne die Zeile von Hand und übernimm den Schlüssel noch einmal."), "warn", "", res.Restricted)
		return
	}
	notice := tr(lang, "Schlüssel übernommen.")
	if res.Already {
		notice = tr(lang, "Dieser Schlüssel stand schon in der authorized_keys – nichts doppelt eingetragen.")
	}
	if !both {
		if err := h.sshKeyRemember(context.WithoutCancel(ctx), getUser(r).ID, "adopt", res); err != nil {
			notice += " " + tr(lang, "Der Stand ließ sich nicht merken (%s); die Karte zeigt ihn als Abweichung.", err.Error())
		}
	}
	note, ok := h.sshKeyToPeer(ctx, lang, cfdByName(r), res)
	notice = strings.TrimSpace(notice + " " + note)
	if res.Added || note != "" {
		h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), sshKeyWhat("Schlüssel übernommen", note), res)
	}
	kind := "ok"
	if !ok {
		kind = "warn"
	}
	h.sshKeyRender(w, r, notice, kind, "", res.Restricted)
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
	st := h.sshHAState(ctx)
	if st.Cluster && sshnode.FPRe.MatchString(fp) {
		h.sshKeyRemoveBoth(ctx, w, r, st, fp)
		return
	}
	res, err := h.sshKeyPost(ctx, "/v1/ssh/key/remove", map[string]string{"fingerprint": fp})
	if err != nil {
		h.sshRender(w, r, err.Error(), "error", false)
		return
	}
	if !res.Removed {
		h.sshRender(w, r, tr(lang, "Dieser Schlüssel ist nicht (mehr) als vom PDH gekennzeichnet in der Datei – nichts entfernt."), "warn", false)
		return
	}
	h.sshKeyForget(ctx, fp)
	h.sshKeyAnnounce(context.WithoutCancel(ctx), cfdByName(r), "Schlüssel entfernt", res)
	h.sshKeyRender(w, r, tr(lang, "Schlüssel entfernt. Die Datei bleibt sonst unverändert; eine Sicherung liegt neben ihr."), "ok", "", false)
}
