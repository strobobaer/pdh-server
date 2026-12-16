package web

// assigneeMoreSQL: SQL-Ausdruck „ +n“ für weitere Zuständige neben der Hauptperson
// (leer, wenn es nur eine gibt). refType ist eine Art aus internal/core/assignees.
func assigneeMoreSQL(refType, alias string) string {
	return `COALESCE((SELECT ' +' || (count(*) - 1) FROM record_assignees rx WHERE rx.ref_type = '` + refType + `' AND rx.ref_id = ` + alias + `.id HAVING count(*) > 1), '')`
}
