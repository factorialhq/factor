package server

import "github.com/factorialhq/factor/mail"

/*
Config is what the framework needs to run an app: its database, file storage, mail, and sign-in providers. The app
embeds it in its own config and loads it from wherever it likes.
*/
type Config struct {
	// BootstrapDbUrl connects to the Postgres server; AppDb is the database on it the app uses.
	BootstrapDbUrl string
	AppDb          string
	// DbPoolMaxConns caps the request pool. Zero leaves the default to the app.
	DbPoolMaxConns int
	FileStorage    FileStorageConfig
	Mail           mail.Config
	Oidc           []OidcProvider
	Saml           []SamlProvider
}

// FileStorageConfig is an S3 or S3-compatible bucket, see pkg/storage.
type FileStorageConfig struct {
	Bucket          string
	Endpoint        string
	Region          string
	AccessKeyID     string
	SecretAccessKey string
}

type OidcProvider struct {
	ClientId     string
	ClientSecret string
	ProviderName string
	ProviderUrl  string
	RedirectUrl  string

	// derived
	LoginUrlPath    string
	RedirectUrlPath string
}

type SamlProvider struct {
	EmailAttribute           string
	EntityID                 string
	IdpMetadataURLOrFilePath string
	ProviderName             string

	// derived
	AcsUrl       string
	AcsUrlPath   string
	LoginUrlPath string
}
