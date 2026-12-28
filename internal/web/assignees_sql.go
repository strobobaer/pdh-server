package web

import "pdh/internal/core/assignees"

// assigneeMoreSQL: SQL-Ausdruck „ +n“ für weitere Zuständige neben der Hauptperson
// (leer, wenn es nur eine gibt). refType ist eine Art aus internal/core/assignees
// (auch der Kurzname „maintenance“).
func assigneeMoreSQL(refType, alias string) string {
	return `COALESCE((SELECT ' +' || (count(*) - 1) FROM record_assignees rx WHERE rx.ref_type = '` + assignees.Ref(refType) + `' AND rx.ref_id = ` + alias + `.id HAVING count(*) > 1), '')`
}
