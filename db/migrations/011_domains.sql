CREATE TABLE site_domains (
  id uuid PRIMARY KEY DEFAULT gen_random_uuid(),
  host text UNIQUE NOT NULL,
  display_host text NOT NULL,
  is_primary boolean NOT NULL DEFAULT false,
  dns_status text NOT NULL DEFAULT 'unchecked' CHECK (dns_status IN ('unchecked','ok','mismatch','error')),
  dns_checked_at timestamptz,
  dns_ips text[] NOT NULL DEFAULT '{}',
  dns_error text NOT NULL DEFAULT '',
  cert_source text NOT NULL DEFAULT 'acme' CHECK (cert_source IN ('acme','custom')),
  cert_status text NOT NULL DEFAULT 'none' CHECK (cert_status IN ('none','pending','valid','failed')),
  cert_not_after timestamptz,
  cert_issuer text NOT NULL DEFAULT '',
  cert_error text NOT NULL DEFAULT '',
  cert_checked_at timestamptz,
  created_at timestamptz NOT NULL DEFAULT now(),
  updated_at timestamptz NOT NULL DEFAULT now()
);
CREATE UNIQUE INDEX site_domains_one_primary ON site_domains (is_primary) WHERE is_primary;

CREATE TABLE site_domain_settings (
  singleton boolean PRIMARY KEY DEFAULT true CHECK (singleton),
  acme_email text NOT NULL DEFAULT '',
  acme_staging boolean NOT NULL DEFAULT false,
  acme_directory text NOT NULL DEFAULT '',
  force_https boolean NOT NULL DEFAULT true,
  redirect_to_primary boolean NOT NULL DEFAULT false,
  hsts_enabled boolean NOT NULL DEFAULT false,
  hsts_max_age integer NOT NULL DEFAULT 31536000 CHECK (hsts_max_age >= 0),
  updated_at timestamptz NOT NULL DEFAULT now()
);
INSERT INTO site_domain_settings(singleton) VALUES(true);

CREATE TABLE domain_certificates (
  domain_id uuid PRIMARY KEY REFERENCES site_domains(id) ON DELETE CASCADE,
  cert_pem text NOT NULL,
  key_nonce bytea NOT NULL,
  key_ciphertext bytea NOT NULL,
  not_after timestamptz NOT NULL,
  issuer text NOT NULL DEFAULT '',
  updated_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE acme_accounts (
  directory text PRIMARY KEY,
  email text NOT NULL DEFAULT '',
  account_uri text NOT NULL DEFAULT '',
  key_nonce bytea NOT NULL,
  key_ciphertext bytea NOT NULL,
  updated_at timestamptz NOT NULL DEFAULT now()
);
