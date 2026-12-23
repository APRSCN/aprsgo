package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// ErrEnvironment marks a malformed or ambiguous configuration override.
// The error identifies the variable without including its value.
var ErrEnvironment = errors.New("invalid configuration environment")

const maxSecretBytes = 64 << 10

// Limit the namespace to configuration sections. In particular, a restart
// passes file descriptors and other private state in APRSGO_UPGRADE_*.
func applyEnvironment(c *StaticConfig) error {
	values := make(map[string]string)
	for _, entry := range os.Environ() {
		key, value, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(key, "APRSGO_SERVER_") || strings.HasPrefix(key, "APRSGO_ADMIN_") || strings.HasPrefix(key, "APRSGO_LOG_") {
			values[key] = value
		}
	}
	if len(values) == 0 {
		return nil
	}
	for _, name := range []string{"APRSGO_SERVER_PASSCODE", "APRSGO_SERVER_PEER_KEYS"} {
		file := name + "_FILE"
		path, ok := values[file]
		if !ok {
			continue
		}
		if _, present := values[name]; present {
			return fmt.Errorf("%w: set only one of %s and %s", ErrEnvironment, name, file)
		}
		secret, err := readSecret(path)
		if err != nil {
			return fmt.Errorf("%w: %s: %w", ErrEnvironment, file, err)
		}
		values[name] = secret
		delete(values, file)
	}
	if err := applyFields(reflect.ValueOf(c).Elem(), "APRSGO", values); err != nil {
		return err
	}
	if len(values) != 0 {
		unknown := make([]string, 0, len(values))
		for key := range values {
			unknown = append(unknown, key)
		}
		return fmt.Errorf("%w: unknown field or index %s", ErrEnvironment, slices.Min(unknown))
	}
	return nil
}

func readSecret(path string) (string, error) {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("expected a readable secret file")
	}
	f, err := os.Open(path)
	if err != nil {
		return "", errors.New("cannot open secret file")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxSecretBytes+1))
	if err != nil || len(data) > maxSecretBytes {
		return "", errors.New("cannot read secret file or file exceeds 64 KiB")
	}
	value := strings.TrimSuffix(strings.TrimSuffix(string(data), "\n"), "\r")
	if value == "" {
		return "", errors.New("empty secret file")
	}
	return value, nil
}

// The same tags define the native configuration and the environment paths.
// Replace a whole collection before applying its indexed overrides, regardless
// of process environment order. An index cannot create or extend a list.
func applyFields(object reflect.Value, prefix string, values map[string]string) error {
	for i := range object.NumField() {
		if len(values) == 0 {
			break
		}
		field := object.Type().Field(i)
		tag := field.Tag.Get("mapstructure")
		if tag == "" || tag == "-" {
			continue
		}
		name := prefix + "_" + strings.ToUpper(tag)
		dst := object.Field(i)
		if dst.Kind() == reflect.Struct {
			if err := applyFields(dst, name, values); err != nil {
				return err
			}
			continue
		}
		if raw, ok := values[name]; ok {
			if err := setField(dst, raw); err != nil {
				return fmt.Errorf("%w: %s: %w", ErrEnvironment, name, err)
			}
			delete(values, name)
		}
		if dst.Kind() == reflect.Slice && dst.Type().Elem().Kind() == reflect.Struct {
			for index := range dst.Len() {
				if err := applyFields(dst.Index(index), name+"_"+strconv.Itoa(index), values); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func setField(dst reflect.Value, raw string) error {
	switch dst.Kind() {
	case reflect.String:
		dst.SetString(raw)
	case reflect.Bool:
		v, err := strconv.ParseBool(raw)
		if err != nil {
			return errors.New("expected a boolean")
		}
		dst.SetBool(v)
	case reflect.Int:
		v, err := strconv.ParseInt(raw, 10, dst.Type().Bits())
		if err != nil {
			return errors.New("expected a decimal integer")
		}
		dst.SetInt(v)
	case reflect.Slice, reflect.Map:
		// Decode into a new value so a smaller key set revokes old keys
		next := reflect.New(dst.Type())
		decoder := json.NewDecoder(strings.NewReader(raw))
		decoder.DisallowUnknownFields()
		if !validCollection(raw) || decoder.Decode(next.Interface()) != nil {
			return errors.New("expected a JSON collection with known fields and matching types")
		}
		dst.Set(next.Elem())
	default:
		return errors.New("unsupported field type")
	}
	return nil
}

// encoding/json silently treats null as a zero value for scalar fields.
// Reject it anywhere in a collection, including port numbers and ACLs.
func validCollection(raw string) bool {
	if !json.Valid([]byte(raw)) {
		return false
	}
	decoder := json.NewDecoder(strings.NewReader(raw))
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			return true
		}
		if err != nil || token == nil {
			return false
		}
	}
}
