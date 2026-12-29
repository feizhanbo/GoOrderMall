-- +goose NO TRANSACTION
-- +goose Up
ALTER TABLE worker_tasks
 ADD KEY idx_task_type_run (task_type,status,next_run_at),
 ADD KEY idx_task_type_lock (task_type,status,locked_until);
-- +goose Down
ALTER TABLE worker_tasks
 DROP KEY idx_task_type_lock,
 DROP KEY idx_task_type_run;
