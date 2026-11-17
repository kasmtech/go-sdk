// Package profile reads and writes kcli's profiles, so a program uses the
// deployment and credentials kcli is set up with: Client(name) is the
// one-line form.
//
// Settings live in ~/.config/kcli/config.toml (XDG_CONFIG_HOME and
// KCLI_CONFIG respected):
//
//	version = 1
//	active_profile = "default"
//
//	[defaults]
//	output = "table"
//	timeout = 30
//
//	[profiles.default]
//	url = "https://kasm.example.com"
//	auth = "api_key"
//	api_key = "..."
//	verify_tls = true
//
// The file is a public interface shared by kcli and the SDKs: a change to its
// shape needs a version bump, and a reader refuses a newer version.
//
// Secrets (API key secret, password, session token, OIDC refresh token) never
// live in this file; they are in the SecretStore. Precedence when resolving a
// value: override > environment > profile > defaults.
package profile

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// Environment variables. Secrets are accepted from the environment (for CI)
// but never from command-line arguments.
const (
	EnvConfig       = "KCLI_CONFIG"         // path to config.toml
	EnvProfile      = "KCLI_PROFILE"        // profile name
	EnvOutput       = "KCLI_OUTPUT"         // table | wide | json | yaml
	EnvURL          = "KASM_URL"            // deployment URL
	EnvAPIKey       = "KASM_API_KEY"        // API key id
	EnvAPIKeySecret = "KASM_API_KEY_SECRET" // API key secret
	EnvSecretStore  = "KCLI_SECRET_STORE"   // keyring | file
	EnvAuth         = "KCLI_AUTH"           // api_key | password, overriding the profile
	EnvUsername     = "KASM_USERNAME"       // username for password auth
	EnvPassword     = "KASM_PASSWORD"       // password for password auth
)

// Auth modes. api_key is a developer API key (HTTP Basic). password signs in
// as a user and sends that session's token (Bearer), which is what the
// self-service ("the caller") operations need, since an API key has no user.
// oidc is reserved for the platform's planned OIDC client authentication.
const (
	AuthAPIKey   = "api_key"
	AuthPassword = "password"
	AuthOIDC     = "oidc"
)

// CurrentVersion is the config.toml schema version this build reads and writes.
const CurrentVersion = 1

// Config is the on-disk document.
type Config struct {
	Version       int                `toml:"version"`
	ActiveProfile string             `toml:"active_profile"`
	Defaults      Defaults           `toml:"defaults"`
	Profiles      map[string]Profile `toml:"profiles"`
}

// Defaults apply to every profile unless overridden.
type Defaults struct {
	Output  string `toml:"output"`
	Timeout int    `toml:"timeout"` // seconds
}

// Profile describes one deployment and how to authenticate to it.
type Profile struct {
	URL       string `toml:"url"`
	Auth      string `toml:"auth"`
	APIKey    string `toml:"api_key,omitempty"`
	Username  string `toml:"username,omitempty"`
	VerifyTLS *bool  `toml:"verify_tls,omitempty"`
	OIDC      *OIDC  `toml:"oidc,omitempty"`
}

// OIDC holds the non-secret half of an OIDC client configuration. Tokens go in
// the secret store. Not yet used by any command.
type OIDC struct {
	Issuer   string   `toml:"issuer"`
	ClientID string   `toml:"client_id"`
	Scopes   []string `toml:"scopes,omitempty"`
}

// New returns an empty configuration with defaults and one empty profile.
func New() *Config {
	return &Config{
		Version:       CurrentVersion,
		ActiveProfile: "default",
		Defaults:      Defaults{Output: "table", Timeout: 30},
		Profiles:      map[string]Profile{"default": {Auth: AuthAPIKey}},
	}
}

// Dir returns the kcli configuration directory.
func Dir() string {
	if p := os.Getenv(EnvConfig); p != "" {
		return filepath.Dir(p)
	}
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "kcli")
	}
	home, err := os.UserHomeDir()
	if err != nil {
		home = "."
	}
	return filepath.Join(home, ".config", "kcli")
}

// Path returns the config file path.
func Path() string {
	if p := os.Getenv(EnvConfig); p != "" {
		return p
	}
	return filepath.Join(Dir(), "config.toml")
}

// Load reads the config file. A missing file yields New().
func Load() (*Config, error) {
	return LoadFrom(Path())
}

// LoadFrom reads a config file at an explicit path.
func LoadFrom(path string) (*Config, error) {
	b, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return New(), nil
	}
	if err != nil {
		return nil, err
	}
	c := &Config{}
	if err := toml.Unmarshal(b, c); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	if c.Version == 0 {
		c.Version = CurrentVersion
	}
	if c.Version > CurrentVersion {
		return nil, fmt.Errorf("%s: config version %d is newer than this kcli understands (%d)", path, c.Version, CurrentVersion)
	}
	if c.Profiles == nil {
		c.Profiles = map[string]Profile{}
	}
	if c.Defaults.Output == "" {
		c.Defaults.Output = "table"
	}
	if c.Defaults.Timeout == 0 {
		c.Defaults.Timeout = 30
	}
	for name, p := range c.Profiles {
		if p.Auth == "" {
			p.Auth = AuthAPIKey
			c.Profiles[name] = p
		}
	}
	return c, nil
}

// Save writes the config with owner-only permissions.
func (c *Config) Save() error {
	return c.SaveTo(Path())
}

// SaveTo writes the config to an explicit path.
func (c *Config) SaveTo(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	b, err := toml.Marshal(c)
	if err != nil {
		return err
	}
	header := "# kcli configuration. Secrets are not stored here; see `kcli config show`.\n"
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, append([]byte(header), b...), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// ProfileNames returns profile names sorted.
func (c *Config) ProfileNames() []string {
	names := make([]string, 0, len(c.Profiles))
	for n := range c.Profiles {
		names = append(names, n)
	}
	sort.Strings(names)
	return names
}

// Overrides are the values supplied on the command line. Empty means unset.
type Overrides struct {
	Profile     string
	URL         string
	Output      string
	Timeout     int
	NoVerifyTLS bool
}

// Resolved is the effective configuration for one invocation.
type Resolved struct {
	ProfileName string
	Profile     Profile
	URL         string
	Auth        string
	APIKey      string
	// APIKeySecret is set only when it came from the environment. Otherwise the
	// caller fetches it from the secret store.
	APIKeySecret string
	Username     string
	// Password is set only when it came from the environment (KASM_PASSWORD).
	Password  string
	VerifyTLS bool
	Timeout   int
	Output    string
}

// Resolve applies precedence (flags > env > profile > defaults) and returns the
// effective settings. It does not require the profile to be fully configured;
// callers that need a client check Resolved.URL and credentials.
func (c *Config) Resolve(o Overrides) (*Resolved, error) {
	name := first(o.Profile, os.Getenv(EnvProfile), c.ActiveProfile, "default")
	p, ok := c.Profiles[name]
	if !ok {
		if len(c.Profiles) == 0 {
			return nil, fmt.Errorf("no profiles configured; run `kcli config init`")
		}
		return nil, fmt.Errorf("profile %q not found; available: %s", name, strings.Join(c.ProfileNames(), ", "))
	}
	r := &Resolved{
		ProfileName:  name,
		Profile:      p,
		URL:          strings.TrimRight(first(o.URL, os.Getenv(EnvURL), p.URL), "/"),
		Auth:         first(os.Getenv(EnvAuth), p.Auth, AuthAPIKey),
		Username:     first(os.Getenv(EnvUsername), p.Username),
		Password:     os.Getenv(EnvPassword),
		APIKey:       first(os.Getenv(EnvAPIKey), p.APIKey),
		APIKeySecret: os.Getenv(EnvAPIKeySecret),
		VerifyTLS:    true,
		Timeout:      c.Defaults.Timeout,
		Output:       first(o.Output, os.Getenv(EnvOutput), c.Defaults.Output),
	}
	if p.VerifyTLS != nil {
		r.VerifyTLS = *p.VerifyTLS
	}
	if o.NoVerifyTLS {
		r.VerifyTLS = false
	}
	if o.Timeout > 0 {
		r.Timeout = o.Timeout
	}
	switch r.Auth {
	case AuthAPIKey, AuthPassword, AuthOIDC:
	default:
		return nil, fmt.Errorf("unknown auth mode %q (%s, %s)", r.Auth, AuthAPIKey, AuthPassword)
	}
	switch r.Output {
	case "table", "wide", "json", "yaml":
	default:
		return nil, fmt.Errorf("unknown output format %q (table, wide, json, yaml)", r.Output)
	}
	return r, nil
}

func first(vals ...string) string {
	for _, v := range vals {
		if v != "" {
			return v
		}
	}
	return ""
}
