package extsync

import (
	"context"
	"strings"
)

// Kommentare einer Seite einlesen (Entwurf 3.7). Läuft nach der Zeilenschleife
// einer Seite und braucht deshalb keine Abfrage je Zeile:
//
//   - EINE Abfrage in die Kommentartabelle für alle Nummern der Seite.
//   - EINE Abfrage in sync_links, um Nummer → PDH-Datensatz zuzuordnen.
//   - Je Kommentar: vormerken (sync_comment_imports), eintragen, vormerken
//     abschließen. Scheitert der Eintrag, wird die Vormerkung zurückgenommen –
//     der nächste Lauf holt ihn nach.
//
// Kommentare sind Beiwerk: ein Fehler hier hält den Lauf nicht an, sondern steht
// als Hinweis im Lauf.

// commentOwnAuthor: Verfasser, den das Hinausschreiben selbst setzt, wenn es
// keinen Benutzernamen kennt (commentValues). Solche Kommentare kommen nicht
// herein – sie sind die eigene Spur im Fremdsystem.
const commentOwnAuthor = "PDH"

func (r *inboundRun) importComments(ctx context.Context, f Foreign, rows []map[string]any) error {
	ct := r.p.CommentTable
	if ct == nil || ct.Table == "" || ct.FKColumn == "" || ct.TextColumn == "" || r.paused {
		return nil
	}
	// Kommentare hängen am EINEN Schlüsselwert der Meldung; bei zusammengesetztem
	// Schlüssel sagt das Paket nichts (wie beim Hinausschreiben).
	if len(r.p.KeyColumns) != 1 {
		return nil
	}
	if r.commentChild == nil {
		child, err := f.Describe(ctx, ct.Schema, ct.Table)
		if err != nil {
			r.hint("comment", "Kommentartabelle nicht lesbar: "+err.Error())
			return nil
		}
		r.commentChild = child
	}
	keys := r.pageCommentKeys(rows)
	if len(keys) == 0 {
		return nil
	}
	links, err := r.in.Store.LinksForKeys(ctx, r.p.ID, keys)
	if err != nil {
		r.hint("comment", "Kommentare: Verknüpfungen nicht lesbar: "+err.Error())
		return nil
	}
	comments, err := ReadComments(ctx, f, r.d, r.commentChild, ct, keys, r.fLoc)
	if err != nil {
		r.hint("comment", "Kommentare nicht lesbar: "+err.Error())
		return nil
	}
	for _, c := range comments {
		link := links[encodeSingle(c.ForeignKey)]
		if link == nil || link.RefID == nil {
			continue // zu dieser Meldung gibt es (noch) keinen PDH-Datensatz
		}
		if strings.EqualFold(strings.TrimSpace(c.Author), commentOwnAuthor) {
			continue // eigener Kommentar im Fremdsystem
		}
		already, err := r.in.Store.ClaimCommentImport(ctx, r.p.ID, link.ID, c.Key)
		if err != nil {
			r.hint("comment", "Kommentar nicht vorgemerkt: "+err.Error())
			return nil
		}
		if already {
			continue
		}
		target := r.targetOf(link.RefType)
		if target == nil {
			_ = r.in.Store.ReleaseCommentImport(ctx, link.ID, c.Key)
			continue
		}
		id, err := target.AddImportedComment(ctx, *link.RefID, c.Text, c.Author, c.At, r.in.SystemUser)
		if err != nil {
			_ = r.in.Store.ReleaseCommentImport(ctx, link.ID, c.Key)
			r.hint("comment", "Kommentar nicht eingetragen: "+err.Error())
			continue
		}
		if err := r.in.Store.FinishCommentImport(ctx, link.ID, c.Key, id); err != nil {
			r.hint("comment", "Kommentar nicht vermerkt: "+err.Error())
		}
		r.commentsIn++
	}
	return nil
}

// pageCommentKeys: die Schlüsselwerte einer Seite in der Form, die in der
// Kommentartabelle steht (der einzige Schlüsselwert der Verknüpfung).
func (r *inboundRun) pageCommentKeys(rows []map[string]any) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(rows))
	for _, row := range rows {
		kv, err := r.d.KeyValues(r.t, r.p.KeyColumns, row)
		if err != nil || len(kv) != 1 {
			continue
		}
		k := strings.TrimSpace(kv[0])
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
	}
	return out
}

// encodeSingle: derselbe Wert in der Form des Verknüpfungsschlüssels, damit
// LinksForKeys die Verknüpfung zur Nummer findet.
func encodeSingle(key string) string { return EncodeKey([]string{key}) }
