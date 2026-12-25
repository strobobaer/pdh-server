package web

import (
	"net/http"
	"strings"

	"pdh/internal/modules/attachments"
)

// Dokumente im Lesebereich (0.82.312): Die dritte Spalte zeigt statt des Verlaufs die Bilder und
// Dateien des Vorgangs. Der Verlauf bleibt auf der Detailseite (Reiter „Historie“).

// feedDoc: ein Anhang in der Spalte „Dokumente“.
type feedDoc struct {
	Name  string
	URL   string
	Image bool
	When  string
}

// feedDocs füllt die Spalte „Dokumente“. Sichtregel wie die Anhangsliste der Schnittstelle
// (apiAttachmentView, dieselbe wie bei /uploads): Art ohne Anhänge oder keine Sicht → DocsOn bleibt
// false und die Vorlage zeigt weiter den Verlauf. rows: höchstens so viele Einträge.
func (h *Handler) feedDocs(r *http.Request, d *workFeedData, rows int) {
	ref := d.Kind.Module
	u := getUser(r)
	if h.db == nil || u == nil || u.ID == "" || !apiAttachmentKinds[ref] || d.ID == "" || !h.apiAttachmentView(r, ref, d.ID) {
		return
	}
	list, err := attachments.NewRepository(h.db).List(r.Context(), ref, d.ID)
	if err != nil {
		return
	}
	hidden, err := h.hiddenProtocolFiles(r.Context(), h.constructionSight(r))
	if err != nil {
		return
	}
	shown := list[:0]
	for _, a := range list {
		if !hidden[a.ID] {
			shown = append(shown, a)
		}
	}
	list = shown
	d.DocsOn = true
	d.DocsTotal = len(list)
	for i, a := range list {
		if rows > 0 && i >= rows {
			break
		}
		d.Docs = append(d.Docs, feedDoc{Name: strings.TrimSpace(a.Filename), URL: a.URL, Image: a.IsImage, When: a.CreatedAt.Local().Format("02.01.2006")})
	}
	d.DocsMore = d.DocsTotal > len(d.Docs)
	if t := feedDetailTab(d.Kind.Key, "docs", ""); t != "" && d.URL != "" {
		d.DocsHref = d.URL + "?tab=docs"
	}
}
