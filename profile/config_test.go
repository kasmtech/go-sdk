package profile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")
	c := New()
	vt := false
	c.Profiles["staging"] = Profile{URL: "https://staging.example.com/", Auth: AuthAPIKey, APIKey: "abc", VerifyTLS: &vt}
	c.ActiveProfile = "staging"
	if err := c.SaveTo(path); err != nil {
		t.Fatal(err)
	}
	st, _ := os.Stat(path)
	if st.Mode().Perm() != 0o600 {
		t.Errorf("perm = %o", st.Mode().Perm())
	}
	got, err := LoadFrom(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.ActiveProfile != "staging" || got.Profiles["staging"].APIKey != "abc" || *got.Profiles["staging"].VerifyTLS != false {
		t.Errorf("loaded = %+v", got)
	}
	if got.Version != CurrentVersion || len(got.Profiles) != 2 {
		t.Errorf("version/profiles = %d/%d", got.Version, len(got.Profiles))
	}
}

func TestMissingFileIsDefaults(t *testing.T) {
	c, err := LoadFrom(filepath.Join(t.TempDir(), "nope.toml"))
	if err != nil || c.ActiveProfile != "default" || c.Defaults.Output != "table" {
		t.Fatalf("got %+v, %v", c, err)
	}
}

func TestResolvePrecedence(t *testing.T) {
	c := New()
	c.Profiles["default"] = Profile{URL: "https://profile.example.com", APIKey: "profile-key", Auth: AuthAPIKey}
	c.Profiles["other"] = Profile{URL: "https://other.example.com", Auth: AuthAPIKey}

	t.Setenv(EnvProfile, "")
	t.Setenv(EnvURL, "")
	t.Setenv(EnvAPIKey, "")
	t.Setenv(EnvAPIKeySecret, "")
	t.Setenv(EnvOutput, "")

	r, err := c.Resolve(Overrides{})
	if err != nil {
		t.Fatal(err)
	}
	if r.ProfileName != "default" || r.URL != "https://profile.example.com" || r.APIKey != "profile-key" || r.Output != "table" || r.Timeout != 30 || !r.VerifyTLS {
		t.Errorf("profile-level resolve = %+v", r)
	}

	t.Setenv(EnvURL, "https://env.example.com/")
	t.Setenv(EnvAPIKey, "env-key")
	t.Setenv(EnvAPIKeySecret, "env-secret")
	t.Setenv(EnvOutput, "json")
	r, _ = c.Resolve(Overrides{})
	if r.URL != "https://env.example.com" || r.APIKey != "env-key" || r.APIKeySecret != "env-secret" || r.Output != "json" {
		t.Errorf("env beats profile: %+v", r)
	}

	r, _ = c.Resolve(Overrides{Profile: "other", URL: "https://flag.example.com", Output: "yaml", Timeout: 5, NoVerifyTLS: true})
	if r.ProfileName != "other" || r.URL != "https://flag.example.com" || r.Output != "yaml" || r.Timeout != 5 || r.VerifyTLS {
		t.Errorf("flag beats env: %+v", r)
	}

	if _, err := c.Resolve(Overrides{Profile: "missing"}); err == nil {
		t.Error("expected error for unknown profile")
	}
	if _, err := c.Resolve(Overrides{Output: "xml"}); err == nil {
		t.Error("expected error for unknown output")
	}
}
