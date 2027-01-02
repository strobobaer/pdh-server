package pdh

import (
	"embed"
	"io/fs"
)

// Lizenztexte des PDH und aller mitgelieferten Bausteine. Sie stecken im Programm (wie Vorlagen und Migrationen,
// programfiles.go), damit die Seite „Impressum & Lizenzen“ immer den Stand dieses Programms zeigt. Die Texte der
// Browser-Bausteine und Schriften liegen neben ihren Dateien in Static.
//
//go:embed LICENSE COPYING.md LICENSE-EXCEPTION.md THIRD_PARTY_LICENSES.md third_party/notices
var licenseFiles embed.FS

// Licenses liefert die Lizenzdateien unter ihren Pfaden im Quellordner (z. B. "THIRD_PARTY_LICENSES.md").
func Licenses() fs.FS { return licenseFiles }
