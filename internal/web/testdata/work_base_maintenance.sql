
		SELECT r.id::text, 'WA-' || lpad(r.number::text, greatest(4, length(r.number::text)), '0') || ' · ' || r.title, COALESCE(r.description, ''), r.status::text, r.priority::text, r.due_date,
		       COALESCE(r.infrastructure_id::text, ''), COALESCE(i.name, ''), COALESCE(NULLIF(TRIM(u.first_name || ' ' || u.last_name), '') || COALESCE((SELECT ' +' || (count(*) - 1) FROM record_assignees rx WHERE rx.ref_type = 'maintenance_task' AND rx.ref_id = r.id HAVING count(*) > 1), ''), g.name, ''), COALESCE((r.assigned_to = $1::uuid OR r.responsible_to = $1::uuid OR r.assigned_group_id IN (SELECT gm.group_id FROM user_group_members gm WHERE gm.user_id = $1::uuid) OR EXISTS (SELECT 1 FROM record_assignees ra WHERE ra.ref_type = 'maintenance_task' AND ra.ref_id = r.id AND ra.user_id = $1::uuid)), false), (r.assigned_to IS NULL AND r.assigned_group_id IS NULL), '', '', r.created_at, COALESCE((r.status = 'open' AND r.due_date::date > CURRENT_DATE + 7
		   AND COALESCE(r.upcoming_from, r.due_date::date) > CURRENT_DATE), false), r.wait_until, COALESCE(r.wait_reason, '')
		  FROM maintenance_tasks r
		  LEFT JOIN infrastructure i ON i.id = r.infrastructure_id
		  LEFT JOIN users u ON u.id = r.assigned_to
		  LEFT JOIN user_groups g ON g.id = r.assigned_group_id