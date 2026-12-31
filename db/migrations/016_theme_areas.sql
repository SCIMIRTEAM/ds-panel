ALTER TABLE theme_bindings
  DROP CONSTRAINT theme_bindings_audience_check,
  ADD CONSTRAINT theme_bindings_audience_check CHECK (audience IN ('home','portal','admin'));

INSERT INTO theme_bindings(audience) VALUES ('home')
  ON CONFLICT (audience) DO NOTHING;
