package config

import (
	"strings"
	"testing"

	"github.com/factorialhq/factor/ratelimit"
)

// BASE_URL must be an https origin, as magic links only go to one; local dev may use http
func TestFromEnvBaseUrl(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		baseUrl  string
		localDev string
		ok       bool
	}{
		{"https://app.example.com", "", true},
		{"https://app.example.com/", "false", true},
		{"http://localhost:5290", "true", true},
		{"http://app.example.com", "", false},
		{"http://app.example.com", "false", false},
		{"localhost:5290", "true", false},
		{"ftp://app.example.com", "true", false},
		{"https://app.example.com:8443", "", true},
		{"https://user:pass@app.example.com", "", false},
		{"https://app.example.com/app", "", false},
		{"https://app.example.com?x=1", "", false},
		{"https://app.example.com?", "", false},
		{"https://app.example.com#top", "", false},
		{"http://localhost:5290/login", "true", false},
		// browsers' Origin has a lowercase host and no default port, so these would refuse every sign-in
		{"https://App.example.com", "", false},
		{"https://app.example.com:443", "", false},
		{"https://app.example.com:", "", false},
		{"http://localhost:80", "true", false},
		{"http://[::1]:5290", "true", true},
	} {
		env := map[string]string{
			"SCAFFOLD_DATABASE_URL": "postgresql://localhost/postgres", "SCAFFOLD_DATABASE": "scaffold",
			"SCAFFOLD_BASE_URL": c.baseUrl, "SCAFFOLD_LOCAL_DEV": c.localDev,
		}
		_, err := FromEnv(func(name string) string { return env[name] })
		if (err == nil) != c.ok {
			t.Errorf("BASE_URL %q, LOCAL_DEV %q: want ok %v, got %v", c.baseUrl, c.localDev, c.ok, err)
		}
	}
}

// Google sign-in needs both its client id and secret, or neither
func TestFromEnvGoogle(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		id, secret string
		ok         bool
	}{
		{"", "", true},
		{"id", "secret", true},
		{"id", "", false},
		{"", "secret", false},
	} {
		env := map[string]string{
			"SCAFFOLD_DATABASE_URL": "postgresql://localhost/postgres", "SCAFFOLD_DATABASE": "scaffold",
			"SCAFFOLD_BASE_URL": "https://app.example.com", "SCAFFOLD_GOOGLE_CLIENT_ID": c.id, "SCAFFOLD_GOOGLE_CLIENT_SECRET": c.secret,
		}
		cfg, err := FromEnv(func(name string) string { return env[name] })
		if (err == nil) != c.ok || err == nil && cfg.GoogleConfigured() != (c.id != "") {
			t.Errorf("id %q, secret %q: want ok %v, got %v (configured %v)", c.id, c.secret, c.ok, err, cfg.GoogleConfigured())
		}
	}
}

// storage is local disk by default, in ./data/files unless SCAFFOLD_STORAGE_DIR says otherwise; S3 needs all its
// settings; any other backend is refused
func TestFromEnvStorage(t *testing.T) {
	t.Parallel()
	s3 := map[string]string{
		"SCAFFOLD_STORAGE": "s3", "SCAFFOLD_S3_BUCKET": "files", "SCAFFOLD_S3_ENDPOINT": "https://s3.example.com", "SCAFFOLD_S3_REGION": "auto",
		"SCAFFOLD_S3_ACCESS_KEY_ID": "key", "SCAFFOLD_S3_SECRET_ACCESS_KEY": "secret",
	}
	for _, c := range []struct {
		name    string
		env     map[string]string
		storage string
		dir     string
		err     string
	}{
		{"default", nil, STORAGE_LOCAL, STORAGE_DIR_DEFAULT, ""},
		{"local", map[string]string{"SCAFFOLD_STORAGE": "local"}, STORAGE_LOCAL, STORAGE_DIR_DEFAULT, ""},
		{"local dir", map[string]string{"SCAFFOLD_STORAGE_DIR": "/var/lib/scaffold/files"}, STORAGE_LOCAL, "/var/lib/scaffold/files", ""},
		{"s3", s3, STORAGE_S3, "", ""},
		{"s3 missing", map[string]string{"SCAFFOLD_STORAGE": "s3", "SCAFFOLD_S3_BUCKET": "files"}, "", "",
			"SCAFFOLD_STORAGE=s3 needs SCAFFOLD_S3_ENDPOINT, SCAFFOLD_S3_REGION, SCAFFOLD_S3_ACCESS_KEY_ID, SCAFFOLD_S3_SECRET_ACCESS_KEY"},
		{"unknown", map[string]string{"SCAFFOLD_STORAGE": "gcs"}, "", "", `SCAFFOLD_STORAGE must be local or s3, not "gcs"`},
	} {
		env := map[string]string{
			"SCAFFOLD_DATABASE_URL": "postgresql://localhost/postgres", "SCAFFOLD_DATABASE": "scaffold",
			"SCAFFOLD_BASE_URL": "https://app.example.com",
		}
		for k, v := range c.env {
			env[k] = v
		}
		cfg, err := FromEnv(func(name string) string { return env[name] })
		if c.err != "" {
			if err == nil || !strings.Contains(err.Error(), c.err) {
				t.Errorf("%s: want error %q, got %v", c.name, c.err, err)
			}
			continue
		}
		if err != nil || cfg.Storage != c.storage || cfg.StorageDir != c.dir {
			t.Errorf("%s: want %s in %q, got %s in %q, %v", c.name, c.storage, c.dir, cfg.Storage, cfg.StorageDir, err)
		}
		if c.storage == STORAGE_S3 && (cfg.FileStorage.Bucket != "files" || cfg.FileStorage.Endpoint != "https://s3.example.com" ||
			cfg.FileStorage.Region != "auto" || cfg.FileStorage.AccessKeyID != "key" || cfg.FileStorage.SecretAccessKey != "secret") {
			t.Errorf("%s: unexpected bucket settings %+v", c.name, cfg.FileStorage)
		}
	}
}

// the proxies trusted by default are on private networks; a bad setting stops the start rather than trusting nothing
func TestFromEnvTrustedProxies(t *testing.T) {
	t.Parallel()
	for setting, trusted := range map[string]int{"": len(ratelimit.PrivateNetworks), "none": 0, "203.0.113.0/24": 1, "nginx": -1} {
		env := map[string]string{
			"SCAFFOLD_DATABASE_URL": "postgresql://localhost/postgres", "SCAFFOLD_DATABASE": "scaffold",
			"SCAFFOLD_BASE_URL": "https://app.example.com", "SCAFFOLD_TRUSTED_PROXIES": setting,
		}
		cfg, err := FromEnv(func(name string) string { return env[name] })
		if (err == nil) != (trusted >= 0) || err == nil && len(cfg.TrustedProxies) != trusted {
			t.Errorf("TRUSTED_PROXIES %q: want %d ranges, got %v %v", setting, trusted, cfg.TrustedProxies, err)
		}
	}
}
