-- NULL on a previously dispatched operation means it predates checkpointing.
-- Such operations cannot safely be restarted from the beginning.
ALTER TABLE service_operations ADD COLUMN checkpoint jsonb
  CHECK (jsonb_typeof(checkpoint) = 'object' AND
         checkpoint - ARRAY['step','positions','order','paid','previous','host','expires']::text[] = '{}'::jsonb);
