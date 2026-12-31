INSERT INTO site_settings(key,value) VALUES('admin_path','/admin') ON CONFLICT (key) DO NOTHING;
CREATE VIEW admin_path_setting AS
 SELECT value,revision FROM site_settings WHERE key='admin_path' WITH LOCAL CHECK OPTION;
