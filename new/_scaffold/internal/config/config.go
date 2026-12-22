// Package config reads the app's settings from SCAFFOLD_* environment variables, see .env.example
package config

import (
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/factorialhq/factor/ratelimit"
	"github.com/factorialhq/factor/server"

	"github.com/joho/godotenv"
)

// Storage backends: where uploaded files are kept
const (
	STORAGE_LOCAL = "local"
	STORAGE_S3    = "s3"
	// STORAGE_DIR_DEFAULT is the local backend's directory when SCAFFOLD_STORAGE_DIR is unset, relative to the working
	// directory
	STORAGE_DIR_DEFAULT = "./data/files"
)

// Config is the framework's settings (server.Config: the database, file storage's S3 bucket and mail) and the app's own
type Config struct {
	server.Config
	// Port the HTTP server listens on
	Port string
	// BaseUrl is the app's origin as browsers see it. Sign-in forms must come from it, and magic links point at it, so
	// it must be https, except in local dev
	BaseUrl string
	// LocalDev sets cookies without Secure, for plain http, creates the database if missing, allows an http BaseUrl,
	// and, when BaseUrl is on localhost, mounts a sign-in as BootstrapUserEmail that needs no email, for requests from
	// this machine
	LocalDev bool
	// BootstrapUserEmail is added as a user when the app migrates, so someone can sign in to a new database
	BootstrapUserEmail string
	// SessionTimeout is how long a login session lasts
	SessionTimeout time.Duration
	// TrustedProxies are the proxies in front of the app, whose word for a client's address the sign-in limits take
	TrustedProxies []netip.Prefix
	// GoogleClientId and GoogleClientSecret are an OAuth client of Google's, whose authorized redirect URI is BaseUrl
	// + /login/google/callback. Both set mounts sign-in and signup with Google; neither leaves it out
	GoogleClientId     string
	GoogleClientSecret string
	// GoogleIssuer is the OIDC issuer Google sign-in discovers, idp.GOOGLE_ISSUER when "". Not a setting: tests point
	// it at a stub provider
	GoogleIssuer string
	// LiveTickInterval is how often live pages (the notes list) read what they show, live.DefaultTickInterval when 0.
	// Not a setting: tests shorten it
	LiveTickInterval time.Duration
	// LiveSessionsInterval is how often open live pages' viewers are checked, still signed in and still allowed to read
	// what they show, app.LIVE_SESSIONS_INTERVAL when 0. Not a setting: tests shorten it
	LiveSessionsInterval time.Duration
	// Storage is the backend uploaded files are kept in: STORAGE_LOCAL, files in StorageDir, or STORAGE_S3, the bucket
	// in FileStorage
	Storage    string
	StorageDir string
}

// GoogleConfigured is whether sign-in with Google is mounted
func (c Config) GoogleConfigured() bool {
	return c.GoogleClientId != "" && c.GoogleClientSecret != ""
}

// Load reads .env in the working directory, when there is one, under the environment (whose values win), then the
// settings
func Load() (Config, error) {
	if err := godotenv.Load(); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Config{}, fmt.Errorf("loading .env: %w", err)
	}
	return FromEnv(os.Getenv)
}

// FromEnv reads the settings through getenv
func FromEnv(getenv func(string) string) (Config, error) {
	get := func(name string) string { return strings.TrimSpace(getenv("SCAFFOLD_" + name)) }
	cfg := Config{
		Config: server.Config{BootstrapDbUrl: get("DATABASE_URL"), AppDb: get("DATABASE")},
		Port:   get("PORT"), BaseUrl: strings.TrimRight(get("BASE_URL"), "/"), BootstrapUserEmail: get("BOOTSTRAP_USER_EMAIL"),
		SessionTimeout: 24 * time.Hour,
	}
	cfg.Mail.ResendApiKey, cfg.Mail.From, cfg.Mail.ReplyTo = get("RESEND_API_KEY"), get("MAIL_FROM"), get("MAIL_REPLY_TO")
	cfg.GoogleClientId, cfg.GoogleClientSecret = get("GOOGLE_CLIENT_ID"), get("GOOGLE_CLIENT_SECRET")
	var errs []error
	errs = append(errs, cfg.readStorage(get))
	if (cfg.GoogleClientId == "") != (cfg.GoogleClientSecret == "") {
		errs = append(errs, errors.New("set both SCAFFOLD_GOOGLE_CLIENT_ID and SCAFFOLD_GOOGLE_CLIENT_SECRET for sign-in with Google, or neither"))
	}
	for name, value := range map[string]string{"DATABASE_URL": cfg.BootstrapDbUrl, "DATABASE": cfg.AppDb, "BASE_URL": cfg.BaseUrl} {
		if value == "" {
			errs = append(errs, fmt.Errorf("SCAFFOLD_%s is required, see .env.example", name))
		}
	}
	proxies, err := ratelimit.ParseProxies(get("TRUSTED_PROXIES"))
	if err != nil {
		errs = append(errs, fmt.Errorf("SCAFFOLD_TRUSTED_PROXIES: %w", err))
	}
	cfg.TrustedProxies = proxies
	if cfg.Port == "" {
		cfg.Port = "5290"
	}
	if v := get("LOCAL_DEV"); v != "" {
		localDev, err := strconv.ParseBool(v)
		errs = append(errs, err)
		cfg.LocalDev = localDev
	}
	// magic links only go out to an https origin: outside local dev nobody could sign in. Only an origin as browsers
	// send it, no user, path, query or fragment, a lowercase host and no default port: forms' Origin headers must
	// equal it and links are built on it
	if cfg.BaseUrl != "" {
		base, err := url.Parse(cfg.BaseUrl)
		defaultPort := err == nil && (base.Scheme == "https" && base.Port() == "443" ||
			base.Scheme == "http" && base.Port() == "80" || strings.HasSuffix(base.Host, ":"))
		origin := err == nil && base.Host != "" && !defaultPort && cfg.BaseUrl == base.Scheme+"://"+strings.ToLower(base.Host)
		https := origin && base.Scheme == "https"
		localHttp := origin && base.Scheme == "http" && cfg.LocalDev
		if !https && !localHttp {
			errs = append(errs, errors.New("SCAFFOLD_BASE_URL must be an https origin, like https://app.example.com (http only with SCAFFOLD_LOCAL_DEV=true)"))
		}
	}
	if v := get("SESSION_TIMEOUT_HOURS"); v != "" {
		hours, err := strconv.Atoi(v)
		if err == nil && hours <= 0 {
			err = errors.New("SCAFFOLD_SESSION_TIMEOUT_HOURS must be positive")
		}
		errs = append(errs, err)
		cfg.SessionTimeout = time.Duration(hours) * time.Hour
	}
	return cfg, errors.Join(errs...)
}

// readStorage reads the storage backend's settings: the local one's directory, or the S3 one's bucket, all of whose
// settings are required
func (cfg *Config) readStorage(get func(string) string) error {
	cfg.Storage = get("STORAGE")
	if cfg.Storage == "" {
		cfg.Storage = STORAGE_LOCAL
	}
	switch cfg.Storage {
	case STORAGE_LOCAL:
		cfg.StorageDir = get("STORAGE_DIR")
		if cfg.StorageDir == "" {
			cfg.StorageDir = STORAGE_DIR_DEFAULT
		}
		return nil
	case STORAGE_S3:
		s3 := &cfg.FileStorage
		settings := []struct {
			name  string
			value *string
		}{
			{"S3_BUCKET", &s3.Bucket}, {"S3_ENDPOINT", &s3.Endpoint}, {"S3_REGION", &s3.Region},
			{"S3_ACCESS_KEY_ID", &s3.AccessKeyID}, {"S3_SECRET_ACCESS_KEY", &s3.SecretAccessKey},
		}
		var missing []string
		for _, setting := range settings {
			*setting.value = get(setting.name)
			if *setting.value == "" {
				missing = append(missing, "SCAFFOLD_"+setting.name)
			}
		}
		if len(missing) > 0 {
			return fmt.Errorf("SCAFFOLD_STORAGE=s3 needs %s, see .env.example", strings.Join(missing, ", "))
		}
		return nil
	default:
		return fmt.Errorf("SCAFFOLD_STORAGE must be %s or %s, not %q", STORAGE_LOCAL, STORAGE_S3, cfg.Storage)
	}
}
