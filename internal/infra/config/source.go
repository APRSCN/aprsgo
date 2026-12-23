package config

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/viper"
)

// DirectiveLogName keeps existing service log and PID paths stable
const DirectiveLogName = "aprsc"

// Source fixes the file and log overrides for startup and each reload.
// With no path the working directory's config_debug.yaml takes precedence.
type Source struct {
	Tier2, NoIS2                               bool
	Path, LogLevel, LogOutput, LogDir, LogName string
}

// Directives reports whether this source uses line-oriented directives. Implicit
// file selection always uses YAML, including a local debug override.
func (src Source) Directives() bool {
	if src.Path == "" {
		return false
	}
	switch strings.ToLower(filepath.Ext(src.Path)) {
	case ".yaml", ".yml", ".json":
		return false
	default:
		return true
	}
}

// Read loads a fresh, validated configuration without changing process state.
// Explicit paths other than YAML or JSON files use line-oriented directives.
func (src Source) Read() (StaticConfig, bool, error) {
	path, debugMode := src.Path, false
	if path == "" {
		path = "config.yaml"
		if _, err := os.Stat("config_debug.yaml"); err == nil {
			path, debugMode = "config_debug.yaml", true
		} else if !os.IsNotExist(err) {
			return StaticConfig{}, false, err
		}
	}
	var c StaticConfig
	if !src.Directives() {
		v := viper.New()
		v.SetConfigFile(path)
		if err := v.ReadInConfig(); err != nil {
			return StaticConfig{}, false, err
		}
		if err := v.UnmarshalExact(&c); err != nil {
			return StaticConfig{}, false, err
		}
	} else {
		f, err := os.Open(path)
		if err != nil {
			return StaticConfig{}, false, err
		}
		defer f.Close()
		c, err = parseDirectives(f)
		if err != nil {
			return StaticConfig{}, false, fmt.Errorf("%s: %w", path, err)
		}
	}
	if err := applyEnvironment(&c); err != nil {
		return StaticConfig{}, false, err
	}
	if c.DirectiveMode {
		if err := validateDirectives(c); err != nil {
			return StaticConfig{}, false, fmt.Errorf("%s: %w", path, err)
		}
	}
	if src.LogOutput != "" {
		c.Log.Output = src.LogOutput
	}
	if src.LogLevel != "" {
		c.Log.Level = src.LogLevel
	}
	if src.LogName != "" {
		c.Log.Name = src.LogName
	}
	if c.Log.Name == "" {
		c.Log.Name = "aprsgo"
		if c.DirectiveMode {
			c.Log.Name = DirectiveLogName
		}
	}
	switch c.Log.Output {
	case "file":
		if src.LogDir != "" || c.Log.File == "" || src.LogName != "" {
			c.Log.File = filepath.Join(src.LogDir, c.Log.Name+".log")
		}
	case "stderr", "stdout", "syslog":
		c.Log.File = ""
	}
	if src.NoIS2 {
		if err := c.disableIS2(); err != nil {
			return StaticConfig{}, false, err
		}
	}
	if err := Validate(c); err != nil {
		return StaticConfig{}, false, err
	}
	c.Tier2 = src.Tier2
	if src.Tier2 {
		if c.Server.LastPositionCache == 0 {
			c.Server.LastPositionCache = 24 * 3600
		}
		if err := ValidateTier2(c); err != nil {
			return StaticConfig{}, false, err
		}
	}
	return c, debugMode, nil
}

// ErrIS2Disabled rejects a link that would require the disabled protocol.
var ErrIS2Disabled = errors.New("binary link settings require IS2")

func (c *StaticConfig) disableIS2() error {
	s := &c.Server
	if len(s.PeerKeys) > 0 || s.PeerKeyTransmit != 0 {
		return ErrIS2Disabled
	}
	for _, u := range s.Uplinks {
		if u.IS2 {
			return ErrIS2Disabled
		}
	}
	for i := range s.Listeners {
		if s.Listeners[i].IS2 {
			return ErrIS2Disabled
		}
		s.Listeners[i].NoIS2Upgrade = true
	}
	c.NoIS2 = true
	s.NoReceived, s.NoReceivedAddr = true, true
	return nil
}
