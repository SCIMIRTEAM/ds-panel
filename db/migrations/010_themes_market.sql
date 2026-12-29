-- A binding follows the active version. Disabling or isolating a theme clears it.
CREATE TABLE theme_bindings (
  audience text PRIMARY KEY CHECK (audience IN ('portal','admin')),
  plugin_id text REFERENCES plugins
);
INSERT INTO theme_bindings(audience) VALUES ('portal'),('admin');

CREATE FUNCTION clear_theme_binding() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  UPDATE theme_bindings SET plugin_id=NULL WHERE plugin_id=NEW.plugin_id;
  RETURN NEW;
END;
$$;
CREATE TRIGGER reset_theme AFTER UPDATE OF state ON plugins
  FOR EACH ROW WHEN (NEW.kind='theme' AND NEW.state<>'enabled')
  EXECUTE FUNCTION clear_theme_binding();

-- Only explicit administrator requests refresh the cache. Revocations survive
-- disconnection and changing sources, including a switch to manual import.
CREATE TABLE market_settings (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  mode text NOT NULL DEFAULT 'off' CHECK (mode IN ('off','offline','remote')),
  endpoint_id text REFERENCES authorized_endpoints,
  catalog_key text REFERENCES trusted_keys(key_id),
  CHECK ((mode='off')=(catalog_key IS NULL)),
  CHECK ((mode='remote')=(endpoint_id IS NOT NULL))
);
INSERT INTO market_settings DEFAULT VALUES;

CREATE TABLE market_entries (
  publisher text NOT NULL,
  plugin_id text NOT NULL,
  version text NOT NULL,
  key_id text NOT NULL REFERENCES trusted_keys(key_id),
  digest text NOT NULL CHECK (digest ~ '^[a-f0-9]{64}$'),
  revoked boolean NOT NULL,
  entry jsonb NOT NULL CHECK (jsonb_typeof(entry)='object'),
  source text NOT NULL,
  listed boolean NOT NULL,
  PRIMARY KEY (publisher,plugin_id,version)
);
CREATE FUNCTION guard_market_entry() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
BEGIN
  IF (OLD.revoked AND NOT NEW.revoked) OR OLD.digest<>NEW.digest THEN
    RAISE EXCEPTION 'immutable release digest or revocation' USING ERRCODE='23514';
  END IF;
  RETURN NEW;
END;
$$;
CREATE TRIGGER protect_market_entry BEFORE UPDATE ON market_entries
  FOR EACH ROW EXECUTE FUNCTION guard_market_entry();
