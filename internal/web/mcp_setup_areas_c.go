package web

// „Einrichten“, Teil c: M365-Signaturen, Firmenstammdaten, Name und Farben, Regeln für
// Benachrichtigungen – alles nur als Vorschlag. Beim Übernehmen wird nur gespeichert: nichts wird
// nach Microsoft 365 übertragen und keine Nachricht verschickt.

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"
)

// ── M365-Signaturen ─────────────────────────────────────────

const setupSignatureMax = 20000

func setupSignatures() setupArea {
	return setupArea{Key: "signaturen", Label: "Signatur (Microsoft 365)", Right: "m365.templates.manage", ProposeOnly: true,
		Help: "Übertragen wird dabei nichts – das Ausrollen bleibt ein eigener Schritt auf der Seite.",
		Fields: []setupField{
			{Key: "name", Label: "Name", Type: "text", Max: 200},
			{Key: "department", Label: "Abteilung", Type: "text", Max: 200},
			{Key: "html", Label: "Inhalt (HTML)", Type: "text", Max: setupSignatureMax},
			{Key: "active", Label: "Aktiv", Type: "bool"},
		},
		Can: func(h *Handler, r *http.Request, _ string) bool { return h.canManageM365(r) },
		URL: func(id string) string { return "/m365?tab=signatures&sig=" + id },
		List: func(h *Handler, r *http.Request) ([]setupItem, error) {
			return h.setupListItems(r.Context(), `SELECT id::text, name || CASE WHEN active THEN '' ELSE ' (inaktiv)' END FROM mail_signatures ORDER BY lower(name) LIMIT 500`)
		},
		Lock: setupLockRows(`SELECT 1 FROM mail_signatures WHERE id = $1::uuid FOR UPDATE`),
		Load: func(_ *Handler, ctx context.Context, q setupDB, id string) (map[string]any, error) {
			var name, dept, html string
			var active bool
			if err := q.QueryRow(ctx, `SELECT name, department, html, active FROM mail_signatures WHERE id = $1::uuid`, id).
				Scan(&name, &dept, &html, &active); err != nil {
				return nil, setupQueryState(err)
			}
			return map[string]any{"name": name, "department": dept, "html": html, "active": active}, nil
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, id string, cur, changed map[string]any) (string, error) {
			state := setupMerge(map[string]any{"active": true}, setupMerge(cur, changed))
			name, dept, html := strings.TrimSpace(setupStr(state, "name")), strings.TrimSpace(setupStr(state, "department")), setupStr(state, "html")
			if err := checkSignature(name, html); err != nil {
				return id, uiError(err.Error())
			}
			if err := signatureLocked(r.Context(), tx, id); err != nil {
				return id, uiError(err.Error())
			}
			return storeSignature(r.Context(), tx, id, name, dept, html, setupBool(state, "active"), getUser(r).ID)
		},
	}
}

// ── Firmenstammdaten ────────────────────────────────────────

func setupCompany() setupArea {
	a := setupArea{Key: "firma", Label: "Firmenstammdaten", Right: permCompanyEdit, Singleton: true, ProposeOnly: true,
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.canEditCompany(r) },
		List: setupNoList,
		Lock: setupLockRows0(`SELECT 1 FROM company_profile WHERE id FOR UPDATE`),
	}
	for _, f := range companyFields {
		a.Fields = append(a.Fields, setupField{Key: f.col, Label: f.label, Type: "text", Max: f.max})
	}
	load := func(ctx context.Context, q setupDB) (companyProfile, error) {
		var p companyProfile
		dest := make([]any, 0, len(companyFields))
		for _, f := range companyFields {
			dest = append(dest, f.ptr(&p))
		}
		err := q.QueryRow(ctx, `SELECT `+companyColumns+` FROM company_profile WHERE id`).Scan(dest...)
		return p, err
	}
	a.Load = func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
		p, err := load(ctx, q)
		if err != nil {
			return nil, setupQueryState(err)
		}
		out := map[string]any{}
		for _, f := range companyFields {
			out[f.col] = *f.ptr(&p)
		}
		return out, nil
	}
	a.Save = func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, _, changed map[string]any) (string, error) {
		old, err := load(r.Context(), tx)
		if err != nil {
			return "", err
		}
		p := old
		for _, f := range companyFields {
			if _, ok := changed[f.col]; ok {
				*f.ptr(&p) = setupStr(changed, f.col)
			}
		}
		if strings.TrimSpace(p.Country) == "" {
			p.Country = "Deutschland"
		}
		if err := validateCompany(&p); err != nil {
			return "", uiError(err.Error())
		}
		_, err = storeCompany(r.Context(), tx, old, p, getUser(r).ID)
		return "", err
	}
	a.After = func(h *Handler, _ *http.Request, _ string, _ map[string]any) error {
		h.resetCompanyCache()
		return nil
	}
	return a
}

// setupLockRows0: Sperre für einen Bereich mit genau einer Zeile (ohne Kennung).
func setupLockRows0(query string) func(*Handler, context.Context, pgx.Tx, string) error {
	return func(_ *Handler, ctx context.Context, tx pgx.Tx, _ string) error {
		_, err := tx.Exec(ctx, query)
		return err
	}
}

// ── Name und Farben ─────────────────────────────────────────

func setupAppearance() setupArea {
	return setupArea{Key: "erscheinungsbild", Label: "Name und Farben", Right: "system.server_config", Singleton: true, ProposeOnly: true,
		Help: "Farbschema „" + customTheme + "“ = Firmenfarbe (theme_color als #RRGGBB).",
		Fields: []setupField{
			{Key: "app_name", Label: "Name des PDH", Type: "text", Max: 40},
			{Key: "theme", Label: "Farbschema", Type: "text", Max: 80},
			{Key: "theme_color", Label: "Firmenfarbe", Type: "text", Max: 7},
		},
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.canBranding(r) },
		Lock: setupLockSettings,
		List: setupNoList,
		Choices: func(h *Handler, _ *http.Request) (map[string][]setupItem, error) {
			b := h.branding()
			list := []setupItem{}
			for _, p := range b.Palettes() {
				list = append(list, setupItem{ID: p.ID, Title: p.Name})
			}
			return map[string][]setupItem{"theme": list}, nil
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			out := map[string]any{}
			for field, k := range map[string]struct{ key, def string }{
				"app_name":    {keyBrandName, "PDH"},
				"theme":       {keyBrandTheme, defaultTheme},
				"theme_color": {keyBrandThemeColor, ""},
			} {
				v, err := setupSetting(ctx, q, k.key, k.def)
				if err != nil {
					return nil, err
				}
				out[field] = v
			}
			return out, nil
		},
		Save: func(h *Handler, r *http.Request, tx pgx.Tx, _ string, cur, changed map[string]any) (string, error) {
			state := setupMerge(cur, changed)
			name, err := checkBrandName(setupStr(state, "app_name"))
			if err != nil {
				return "", uiError(err.Error())
			}
			theme, color := setupStr(state, "theme"), strings.ToLower(strings.TrimSpace(setupStr(state, "theme_color")))
			if err := h.checkBrandTheme(theme, color); err != nil {
				return "", uiError(err.Error())
			}
			for key, v := range map[string]string{keyBrandName: name, keyBrandTheme: theme, keyBrandThemeColor: color} {
				if err := putSetting(r.Context(), tx, key, v); err != nil {
					return "", err
				}
			}
			return "", nil
		},
		After: func(*Handler, *http.Request, string, map[string]any) error {
			resetBrandingCache()
			return nil
		},
	}
}

// ── Regeln für Benachrichtigungen ───────────────────────────

func setupNotifications() setupArea {
	return setupArea{Key: "benachrichtigungen", Label: "Regeln für Benachrichtigungen", Right: permManageRoles, Singleton: true, ProposeOnly: true,
		Help: "Push auf das Handy bei neuen Störungen und Tickets. Beim Übernehmen wird nichts verschickt; alte Vorgänge lösen nichts aus.",
		Fields: []setupField{
			{Key: "enabled", Label: "Eingeschaltet", Type: "bool"},
			{Key: "groups_fault", Label: "Gruppen bei Störungen", Type: "strings"},
			{Key: "groups_ticket", Label: "Gruppen bei Tickets", Type: "strings"},
			{Key: "repeat_seconds", Label: "Wiederholen alle (Sekunden)", Type: "int", Min: 30, Max: 600},
			{Key: "max_minutes", Label: "Höchstens (Minuten)", Type: "int", Min: 5, Max: 720},
		},
		Can:  func(h *Handler, r *http.Request, _ string) bool { return h.coreMay(r, permManageRoles) },
		Lock: setupLockSettings,
		List: setupNoList,
		Choices: func(h *Handler, r *http.Request) (map[string][]setupItem, error) {
			return h.setupChoiceLists(r.Context(), map[string]string{"groups": setupGroupsSQL})
		},
		Load: func(_ *Handler, ctx context.Context, q setupDB, _ string) (map[string]any, error) {
			v := map[string]string{}
			for _, k := range []string{keyPushEnabled, keyPushGroupsFault, keyPushGroupsTick, keyPushRepeat, keyPushMaxMinutes} {
				s, err := setupSetting(ctx, q, k, "")
				if err != nil {
					return nil, err
				}
				v[k] = s
			}
			rep, _ := strconv.Atoi(v[keyPushRepeat])
			mx, _ := strconv.Atoi(v[keyPushMaxMinutes])
			return map[string]any{"enabled": v[keyPushEnabled] == "1",
				"groups_fault": append([]string{}, splitIDs(v[keyPushGroupsFault])...), "groups_ticket": append([]string{}, splitIDs(v[keyPushGroupsTick])...),
				"repeat_seconds": pushClamp(rep, 30, 600, pushDefaultRepeat), "max_minutes": pushClamp(mx, 5, 720, pushDefaultMax)}, nil
		},
		Save: func(_ *Handler, r *http.Request, tx pgx.Tx, _ string, cur, changed map[string]any) (string, error) {
			ctx := r.Context()
			state := setupMerge(cur, changed)
			fault, ticket := setupStrings(state, "groups_fault"), setupStrings(state, "groups_ticket")
			for _, id := range append(append([]string{}, fault...), ticket...) {
				var ok bool
				if isUUIDString(id) {
					if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM user_groups WHERE id = $1::uuid)`, id).Scan(&ok); err != nil {
						return "", err
					}
				}
				if !ok {
					return "", uiError("Gruppe nicht gefunden.")
				}
			}
			on := setupBool(state, "enabled")
			for k, v := range pushSettingsValues(on, setupBool(cur, "enabled"), fault, ticket, setupInt(state, "repeat_seconds"), setupInt(state, "max_minutes")) {
				if err := putSetting(ctx, tx, k, v); err != nil {
					return "", err
				}
			}
			return "", nil
		},
		After: func(h *Handler, r *http.Request, _ string, _ map[string]any) error {
			ctx := context.WithoutCancel(r.Context())
			on := h.pushSettings(ctx).Enabled
			pushFlagStore(on)
			if on {
				_, err := h.pushVAPIDKeys(ctx)
				return err
			}
			return nil
		},
	}
}
