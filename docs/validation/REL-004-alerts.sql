-- One active alert per platform record. No payload, credentials or customer data.
SELECT CONCAT('T', id) AS alert_key, status AS state
FROM worker_tasks WHERE status = 'FAILED'
UNION ALL
SELECT CONCAT('O', id), status
FROM outbox_events WHERE status = 'DEAD'
UNION ALL
SELECT CONCAT('I', id), status
FROM inspection_issue WHERE status IN ('OPEN', 'RECHECK');
