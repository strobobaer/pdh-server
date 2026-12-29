package web

// IT-Assets im neuen Rahmen (0.90.0 Paket 5b, Bereich Anlagen): links der Baum Kategorie → Gerät,
// Mitte Liste bzw. Detailseite, Funktionen im Menüband (Neues Asset, QR-Etiketten, Kategorien,
// Netz-Abgleich). Sicht wie die Liste: itVisibleIDs (Recht samt Abteilung, Beteiligte).

import (
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"

	"pdh/internal/modules/it"
)

// itTreeAsset: ein Gerät im Baum (nur, was der Baum zeigt).
type itTreeAsset struct {
	ID, Name, Type, Status, IP, Host string
	Offline                          bool
}

// itTreeInput: Eingaben des Baums. Cats in Reihenfolge der Kategorien; Assets schon nach Sicht
// gefiltert. Type/Net: Filter der Liste; SelID: Gerät der Detailseite.
type itTreeInput struct {
	Cats             []it.Category
	Assets           []itTreeAsset
	Type, Net, SelID string
	Lang             string
}

const itTreeNoCat = "c:ohne"

// buildITTree: Kategorien mit ihren Geräten (Geräte nach Namen). Geräte einer unbekannten oder
// ausgeblendeten Kategorie stehen unter dem Schlüssel der Kategorie, damit nichts verschwindet.
func buildITTree(in itTreeInput) treeView {
	lang := in.Lang
	byType := map[string][]itTreeAsset{}
	for _, a := range in.Assets {
		if in.Net == "offline" && !a.Offline {
			continue
		}
		byType[a.Type] = append(byType[a.Type], a)
	}
	leafOf := func(a itTreeAsset) treeLeaf {
		l := treeLeaf{ID: a.ID, Title: a.Name, URL: "/it/" + url.PathEscape(a.ID), Active: a.ID == in.SelID}
		switch {
		case a.IP != "" && a.Host != "":
			l.Note = a.IP + " · " + a.Host
		case a.IP != "":
			l.Note = a.IP
		default:
			l.Note = a.Host
		}
		switch {
		case a.Offline:
			l.StatusLabel, l.StatusTone = tr(lang, "offline"), "err"
		case a.Status == "maintenance":
			l.StatusLabel, l.StatusTone = tr(lang, "Wartung"), "warn"
		case a.Status == "inactive":
			l.StatusLabel, l.StatusTone = tr(lang, "Inaktiv"), "muted"
		case a.Status == "retired":
			l.StatusLabel, l.StatusTone = tr(lang, "Außer Dienst"), "muted"
		}
		return l
	}
	groupOf := func(key, name, icon string) areaGroup {
		list := byType[key]
		sort.SliceStable(list, func(i, j int) bool { return strings.ToLower(list[i].Name) < strings.ToLower(list[j].Name) })
		g := areaGroup{ID: "c:" + key, Name: name, Icon: icon, URL: itListURL(key, in.Net)}
		for _, a := range list {
			g.Leaves = append(g.Leaves, leafOf(a))
		}
		delete(byType, key)
		return g
	}
	var groups []areaGroup
	for _, c := range in.Cats {
		if len(byType[c.Key]) == 0 {
			continue
		}
		icon := c.Icon
		if icon == "" {
			icon = "ti-device-desktop"
		}
		groups = append(groups, groupOf(c.Key, c.Name, icon))
	}
	rest := make([]string, 0, len(byType))
	for k := range byType {
		rest = append(rest, k)
	}
	sort.Strings(rest)
	for _, k := range rest {
		name := k
		if name == "" {
			name = tr(lang, "Ohne Kategorie")
		}
		g := groupOf(k, name, "ti-device-desktop")
		if k == "" {
			// ohne Kategorie gibt es keinen Filterwert der Liste – kein Verweis (sonst die ungefilterte Liste)
			g.ID, g.URL = itTreeNoCat, ""
		}
		groups = append(groups, g)
	}
	sel := ""
	if in.Type != "" {
		sel = "c:" + in.Type
	}
	return buildAreaTree(areaTreeInput{Groups: groups, SelNode: sel, SelLeaf: in.SelID})
}

// itFrameIn: was die Seite für Baum und Menüband mitgibt.
type itFrameIn struct {
	all     []*it.Asset
	visible map[string]bool // nil = alle
	cats    []it.Category
	asset   *it.Asset // Detailseite; nil = Liste
	marked  bool      // … zum Löschen vorgemerkt
	netOpen int       // offene Vorschläge des Netz-Abgleichs (Zahl an der Taste)
}

// attachITFrame: Baum und Menüband der IT-Seiten (nur neuer Rahmen).
func (h *Handler) attachITFrame(r *http.Request, b *BaseData, in itFrameIn) {
	if b == nil || !b.NewFrame {
		return
	}
	q := r.URL.Query()
	f := &areaFrame{Key: "it", Acts: h.itPageActs(r, b, in.asset, in.marked, in.netOpen)}
	if areaTreeWanted(r, b) {
		var assets []itTreeAsset
		for _, a := range in.all {
			if in.visible != nil && !in.visible[a.ID] {
				continue
			}
			assets = append(assets, itTreeAsset{ID: a.ID, Name: a.Name, Type: string(a.Type), Status: string(a.Status),
				IP: a.IPAddress, Host: a.Hostname, Offline: a.NetSource != "" && !a.NetDetached && a.NetState == "offline"})
		}
		net, typ, sel, view := q.Get("net"), q.Get("type"), "", "tree"
		if net != "offline" {
			net = ""
		}
		if in.asset != nil {
			typ, sel, view, net = "", in.asset.ID, "detail", ""
		} else if typ != "" || net != "" || q.Get("fehlt") == "1" || q.Get("baum") != "1" && len(assets) <= 1 { // „fehlt“: der Hinweis steht über der Liste
			view = "list"
		}
		v := buildITTree(itTreeInput{Cats: in.cats, Assets: assets, Type: typ, Net: net, SelID: sel, Lang: b.Lang})
		areaTreeHead(&v, "it", "/it", tr(b.Lang, "IT-Assets"), tr(b.Lang, "Alle IT-Assets"), "ti-server-2", itListURL("", net), view)
		v.BackURL = "/it?baum=1"
		offline := 0
		for _, a := range assets {
			if a.Offline {
				offline++
			}
		}
		v.Chips = []workChip{
			{Key: "all", Label: tr(b.Lang, "Alle"), URL: itListURL(typ, ""), Count: len(assets), Active: net == ""},
			{Key: "offline", Label: tr(b.Lang, "Nur offline"), URL: itListURL(typ, "offline"), Count: offline, Active: net == "offline"},
		}
		f.Tree = &v
	}
	attachAreaFrame(b, f)
}

// itPageActs: Menüband der IT-Seiten. Neues Asset braucht it.edit (irgendwo: mit einer Anlage der
// eigenen Abteilung, ohne Anlage überall – das prüft der Server beim Anlegen).
func (h *Handler) itPageActs(r *http.Request, b *BaseData, a *it.Asset, marked bool, netOpen int) pageActs {
	l := func(s string) string { return tr(b.Lang, s) }
	_, anywhere := h.workPermFuncs(r, nil)
	label := h.workPermLabels(r)
	canNew := areaAct(b.Lang, anywhere("it.edit"), label("it.edit"))
	tpl := tplListe
	if a != nil {
		tpl = tplDetail
	}
	acts := pageActs{Std: defaultStd(b, tpl)}
	neu := stdItem{Label: l("Neues Asset"), Arg: "show:new-asset"}
	if a != nil {
		neu = stdItem{Label: l("Neues Asset"), Href: "/it?neu=1"}
	}
	if !canNew.OK {
		neu = stdItem{Label: l("Neues Asset"), Why: canNew.Why}
	}
	acts.Std.Item[stdNew] = neu
	if a != nil {
		acts.Std.Item[stdSave] = stdItem{Why: l("Gespeichert wird im Formular.")}
		acts.Std.Item[stdCancel] = stdItem{Why: l("Gespeichert wird im Formular.")}
	}
	var items []ribbonItem
	if a != nil {
		id := url.PathEscape(a.ID)
		edit := areaAct(b.Lang, h.itNetCan(r, "it.edit", a.ID), label("it.edit"))
		pen := ribbonItem{Key: "it-edit", Label: l("Bearbeiten"), Icon: "ti-edit"}
		if edit.OK {
			pen.Href = "/it/" + id + "?edit=1"
		}
		// Öffnet die Übersicht: Vorgänge, Zeiten, Grund und Kennwort – dort auch „Zum Löschen vormerken“ (it_deletion_web.go)
		del := ribbonItem{Key: "it-delete", Label: l("Löschen …"), Icon: "ti-trash", Action: "post-open", Arg: "/it/" + id + "/delete-web",
			Tip: l("Zeigt zuerst, was mit den Vorgängen geschieht. Dort sofort löschen oder für später vormerken.")}
		can := areaAct(b.Lang, h.isAreaAdmin(r, "it_asset", a.ID), label(itNetPermAdmin))
		if !can.OK {
			del = ribbonItem{Key: del.Key, Label: del.Label, Icon: del.Icon, Why: can.Why}
		}
		items = append(items, stockGate(b.Lang, pen, edit), del)
		if marked && can.OK {
			items = append(items, ribbonItem{Key: "it-unmark", Label: l("Vormerkung aufheben"), Icon: "ti-trash-off", Action: "post-open", Arg: "/it/" + id + "/unmark-web"})
		}
		items = append(items,
			ribbonItem{Key: "it-qr", Label: l("QR & Vorgänge"), Icon: "ti-qrcode", Href: "/a/" + id, Tip: l("Infoseite mit offenen Vorgängen – Ziel des QR-Codes")},
			ribbonItem{Key: "it-label", Label: l("Etikett drucken"), Icon: "ti-printer", Href: "/a/labels?it=" + id, Blank: true})
	} else {
		items = append(items, ribbonItem{Key: "it-labels", Label: l("QR-Etiketten"), Icon: "ti-qrcode", Href: "/a/labels?it_all=1", Blank: true,
			Tip: l("QR-Etiketten aller sichtbaren IT-Assets drucken")})
		pick := ribbonItem{Key: "it-pick", Label: l("Auswählen"), Icon: "ti-select-all", Action: "pick", Arg: "pickbox-it", Tip: l("Mehrere IT-Assets auswählen und löschen")}
		can := areaAct(b.Lang, h.itDelMay(r), label(itNetPermAdmin))
		if !can.OK {
			pick = ribbonItem{Key: pick.Key, Label: pick.Label, Icon: pick.Icon, Why: can.Why}
		}
		items = append(items, pick)
		if can.OK {
			items = append(items, ribbonItem{Key: "it-deletions", Label: l("Löschungen"), Icon: "ti-trash-x", Href: itDelURL, Tip: l("Vorgemerkte IT-Assets und Protokoll der Löschungen")})
		}
	}
	netLabel := l("Netz-Abgleich")
	if netOpen > 0 {
		netLabel = fmt.Sprintf("%s (%d)", netLabel, netOpen)
	}
	items = append(items,
		ribbonItem{Key: "it-categories", Label: l("Kategorien"), Icon: "ti-category", Href: "/it/categories", Tip: l("IT-Kategorien pflegen: Namen, Symbole, Überwachung und Karenz")},
		ribbonItem{Key: "it-net", Label: netLabel, Icon: "ti-network", Href: "/it/net", Tip: l("Netz-Abgleich mit UniFi, Omada und SNMP: Zustand, Vorschläge, Einstellungen")})
	acts.Band = []ribbonGroup{{Label: l("IT"), Items: items}}
	return acts
}
