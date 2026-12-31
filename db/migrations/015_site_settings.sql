CREATE TABLE site_profile (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  name text NOT NULL DEFAULT 'DS-Panel' CHECK (char_length(name) BETWEEN 1 AND 80),
  subtitle text NOT NULL DEFAULT '' CHECK (char_length(subtitle) <= 160),
  description text NOT NULL DEFAULT '' CHECK (char_length(description) <= 500),
  logo_light_key text NOT NULL DEFAULT '',
  logo_light_mime text NOT NULL DEFAULT '',
  logo_light_digest text NOT NULL DEFAULT '',
  logo_light_version text NOT NULL DEFAULT '',
  logo_dark_key text NOT NULL DEFAULT '',
  logo_dark_mime text NOT NULL DEFAULT '',
  logo_dark_digest text NOT NULL DEFAULT '',
  logo_dark_version text NOT NULL DEFAULT '',
  favicon_key text NOT NULL DEFAULT '',
  favicon_mime text NOT NULL DEFAULT '',
  favicon_digest text NOT NULL DEFAULT '',
  favicon_version text NOT NULL DEFAULT '',
  footer text NOT NULL DEFAULT '' CHECK (char_length(footer) <= 500),
  icp text NOT NULL DEFAULT '' CHECK (char_length(icp) <= 120),
  contact_email text NOT NULL DEFAULT '' CHECK (char_length(contact_email) <= 254),
  contact_qq text NOT NULL DEFAULT '' CHECK (char_length(contact_qq) <= 64),
  contact_telegram text NOT NULL DEFAULT '' CHECK (char_length(contact_telegram) <= 120),
  contact_phone text NOT NULL DEFAULT '' CHECK (char_length(contact_phone) <= 64),
  seo_title text NOT NULL DEFAULT '' CHECK (char_length(seo_title) <= 120),
  seo_description text NOT NULL DEFAULT '' CHECK (char_length(seo_description) <= 300),
  seo_keywords text NOT NULL DEFAULT '' CHECK (char_length(seo_keywords) <= 300),
  language text NOT NULL DEFAULT 'zh-CN' CHECK (language IN ('zh-CN','zh-TW')),
  timezone text NOT NULL DEFAULT 'Asia/Shanghai' CHECK (char_length(timezone) BETWEEN 1 AND 64),
  currency_symbol text NOT NULL DEFAULT '' CHECK (char_length(currency_symbol) <= 16),
  revision bigint NOT NULL DEFAULT 1 CHECK (revision >= 1),
  updated_at timestamptz NOT NULL DEFAULT now()
);

INSERT INTO site_profile(singleton, name, timezone)
SELECT
  true,
  left(coalesce(nullif(btrim((SELECT value FROM site_settings WHERE key='name')), ''), 'DS-Panel'), 80),
  left(coalesce(nullif(btrim((SELECT value FROM site_settings WHERE key='timezone')), ''), 'Asia/Shanghai'), 64)
ON CONFLICT (singleton) DO NOTHING;
