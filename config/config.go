// Package config resolves runtime settings independently of any user interface.
package config

import (
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type Value struct {
	Value  string `json:"value"`
	Source string `json:"source"`
}
type Config struct {
	Values map[string]Value `json:"values"`
}

// Resolve applies explicit options, environment variables and defaults in that order.
// A library caller must supply db explicitly or through JIG_DB.
func Resolve(explicit map[string]string, lookup func(string) (string, bool), defaults map[string]string, remote bool) (Config, error) {
	if lookup == nil {
		lookup = os.LookupEnv
	}
	names := []string{"db", "workdir", "model", "model-base-url", "api-key-env", "model-timeout-ms", "listen", "server"}
	envs := []string{"JIG_DB", "JIG_WORKDIR", "JIG_MODEL", "JIG_MODEL_BASE_URL", "JIG_API_KEY_ENV", "JIG_MODEL_TIMEOUT_MS", "JIG_LISTEN", "JIG_SERVER"}
	values := make(map[string]Value, len(names))
	for i, name := range names {
		v, ok := explicit[name]
		source := "argument"
		if !ok {
			v, ok = lookup(envs[i])
			source = envs[i]
		}
		if !ok {
			v, ok = defaults[name]
			source = "default"
		}
		if !ok {
			switch name {
			case "workdir":
				v = "."
			case "model-timeout-ms":
				v = "30000"
			case "listen":
				v = "127.0.0.1:8080"
			}
			source = "default"
		}
		if strings.TrimSpace(v) == "" && source != "default" {
			return Config{}, fmt.Errorf("%s (%s) must not be empty; provide a valid value", name, source)
		}
		values[name] = Value{v, source}
	}
	invalid := func(name, reason string) (Config, error) {
		return Config{}, fmt.Errorf("%s (%s): %s", name, values[name].Source, reason)
	}
	if values["db"].Value == "" {
		return invalid("db", "database path is required")
	}
	for _, name := range []string{"db", "workdir"} {
		v := values[name]
		if name == "workdir" && remote {
			continue
		}
		if v.Value == "" {
			return invalid(name, "path is required")
		}
		abs, err := filepath.Abs(v.Value)
		if err != nil {
			return invalid(name, err.Error())
		}
		v.Value = abs
		values[name] = v
	}
	model, base := values["model"].Value, values["model-base-url"].Value
	if (model == "") != (base == "") {
		return invalid("model", "model and model-base-url must be configured together")
	}
	for _, name := range []string{"model-base-url", "server"} {
		if v := values[name].Value; v != "" {
			u, err := url.Parse(v)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil || (name == "model-base-url" && (u.ForceQuery || u.RawQuery != "" || u.Fragment != "")) {
				return invalid(name, "must be an HTTP(S) URL without credentials")
			}
		}
	}
	if name := values["api-key-env"].Value; name != "" {
		if !regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`).MatchString(name) {
			return invalid("api-key-env", "must name an environment variable")
		}
		if key, ok := lookup(name); !ok || key == "" {
			return invalid("api-key-env", fmt.Sprintf("credential environment variable %s is missing or empty; set it in the Jig process environment", name))
		}
	}
	n, err := strconv.Atoi(values["model-timeout-ms"].Value)
	if err != nil || n <= 0 || n > 600000 {
		return invalid("model-timeout-ms", "must be a positive integer at most 600000")
	}
	host, port, err := net.SplitHostPort(values["listen"].Value)
	if err != nil || host == "" {
		return invalid("listen", "must contain a host and port")
	}
	n, err = strconv.Atoi(port)
	if err != nil || n < 0 || n > 65535 {
		return invalid("listen", "port must be between 0 and 65535")
	}
	return Config{values}, nil
}

// Redacted returns a copy suitable for display. URL query values can contain secrets.
func (c Config) Redacted() Config {
	values := make(map[string]Value, len(c.Values))
	for name, value := range c.Values {
		if name == "model-base-url" || name == "server" {
			if u, err := url.Parse(value.Value); err == nil && u.RawQuery != "" {
				u.RawQuery = "redacted"
				value.Value = u.String()
			}
		}
		values[name] = value
	}
	return Config{Values: values}
}
