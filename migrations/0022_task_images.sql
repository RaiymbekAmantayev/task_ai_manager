-- Screenshots attached to tasks. The files live in DATA_DIR/task-images (not in the database dumps) and
-- are removed 10 days after the task is closed.
CREATE TABLE task_images (
  id         uuid PRIMARY KEY DEFAULT uuidv7(),
  task_id    uuid NOT NULL REFERENCES tasks(id) ON DELETE CASCADE,
  media_type text NOT NULL,
  created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX task_images_task ON task_images(task_id);
