package profile

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"

	"github.com/pelletier/go-toml/v2"
	"github.com/zalando/go-keyring"
)

// Secret names, stored per profile.
const (
	SecretAPIKeySecret = "api_key_secret"
	SecretPassword     = "password"
	// SecretSessionToken caches a password login's session token as
	// "<username>\n<token>", reused until the token expires.
	SecretSessionToken = "session_token"
	SecretOIDCRefresh  = "oidc_refresh_token"
)

const service = "kcli"

// ErrNoSecret is returned when no value is stored.
var ErrNoSecret = errors.New("secret not found")

// SecretStore is a per-profile secret store.
type SecretStore interface {
	Get(profile, key string) (string, error)
	Set(profile, key, value string) error
	Delete(profile, key string) error
	// Name identifies the backend for `kcli config show`.
	Name() string
}

// OpenSecrets returns the secret store for the profiles in configDir. The
// system keyring (macOS Keychain, Secret Service, Windows Credential Manager)
// is preferred. When it is unavailable, typically on headless Linux without
// D-Bus, secrets fall back to an owner-only credentials.toml in configDir.
// KCLI_SECRET_STORE=keyring|file forces one or the other. warn receives a
// one-line notice the first time a fallback happens; nil discards it.
func OpenSecrets(configDir string, warn io.Writer) (SecretStore, error) {
	if warn == nil {
		warn = io.Discard
	}
	file := &fileStore{path: filepath.Join(configDir, "credentials.toml")}
	switch os.Getenv(EnvSecretStore) {
	case "keyring":
		return keyringStore{}, nil
	case "file":
		return file, nil
	case "":
		return &autoStore{primary: keyringStore{}, fallback: file, warn: warn}, nil
	default:
		return nil, fmt.Errorf("%s must be keyring or file", EnvSecretStore)
	}
}

// --- keyring -----------------------------------------------------------------

type keyringStore struct{}

func account(profile, key string) string { return key + ":" + profile }

func (keyringStore) Name() string { return "keyring" }

func (keyringStore) Get(profile, key string) (string, error) {
	v, err := keyring.Get(service, account(profile, key))
	if errors.Is(err, keyring.ErrNotFound) {
		return "", ErrNoSecret
	}
	return v, err
}

func (keyringStore) Set(profile, key, value string) error {
	return keyring.Set(service, account(profile, key), value)
}

func (keyringStore) Delete(profile, key string) error {
	err := keyring.Delete(service, account(profile, key))
	if errors.Is(err, keyring.ErrNotFound) {
		return ErrNoSecret
	}
	return err
}

// --- file ----------------------------------------------------------------------

type fileStore struct {
	path string
	mu   sync.Mutex
}

func (f *fileStore) Name() string { return "file (" + f.path + ")" }

func (f *fileStore) load() (map[string]map[string]string, error) {
	data := map[string]map[string]string{}
	b, err := os.ReadFile(f.path)
	if errors.Is(err, os.ErrNotExist) {
		return data, nil
	}
	if err != nil {
		return nil, err
	}
	if err := toml.Unmarshal(b, &data); err != nil {
		return nil, fmt.Errorf("%s: %w", f.path, err)
	}
	return data, nil
}

func (f *fileStore) save(data map[string]map[string]string) error {
	if err := os.MkdirAll(filepath.Dir(f.path), 0o700); err != nil {
		return err
	}
	b, err := toml.Marshal(data)
	if err != nil {
		return err
	}
	tmp := f.path + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, f.path)
}

func (f *fileStore) Get(profile, key string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.load()
	if err != nil {
		return "", err
	}
	v, ok := data[profile][key]
	if !ok {
		return "", ErrNoSecret
	}
	return v, nil
}

func (f *fileStore) Set(profile, key, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.load()
	if err != nil {
		return err
	}
	if data[profile] == nil {
		data[profile] = map[string]string{}
	}
	data[profile][key] = value
	return f.save(data)
}

func (f *fileStore) Delete(profile, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	data, err := f.load()
	if err != nil {
		return err
	}
	if _, ok := data[profile][key]; !ok {
		return ErrNoSecret
	}
	delete(data[profile], key)
	if len(data[profile]) == 0 {
		delete(data, profile)
	}
	return f.save(data)
}

// --- auto --------------------------------------------------------------------------

type autoStore struct {
	primary  SecretStore
	fallback SecretStore
	warn     io.Writer
	once     sync.Once
}

func (a *autoStore) Name() string { return a.primary.Name() + ", falling back to " + a.fallback.Name() }

func (a *autoStore) warnOnce(err error) {
	a.once.Do(func() {
		fmt.Fprintf(a.warn, "warning: system keyring unavailable (%v); using %s\n", err, a.fallback.Name())
	})
}

func (a *autoStore) Get(profile, key string) (string, error) {
	v, err := a.primary.Get(profile, key)
	if err == nil {
		return v, nil
	}
	if errors.Is(err, ErrNoSecret) {
		// Not in the keyring; it may have been written to the file earlier.
		return a.fallback.Get(profile, key)
	}
	a.warnOnce(err)
	return a.fallback.Get(profile, key)
}

func (a *autoStore) Set(profile, key, value string) error {
	if err := a.primary.Set(profile, key, value); err != nil {
		a.warnOnce(err)
		return a.fallback.Set(profile, key, value)
	}
	return nil
}

func (a *autoStore) Delete(profile, key string) error {
	err := a.primary.Delete(profile, key)
	if err != nil && !errors.Is(err, ErrNoSecret) {
		a.warnOnce(err)
	}
	ferr := a.fallback.Delete(profile, key)
	if err == nil || ferr == nil {
		return nil
	}
	return ErrNoSecret
}
