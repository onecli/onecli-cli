package validate

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
)

// ResourceID validates a resource identifier (agent ID, secret ID, etc.).
// Rejects path traversal, query param injection, percent-encoding, and control characters.
func ResourceID(id string) error {
	if id == "" {
		return fmt.Errorf("must not be empty")
	}
	if err := NoControlChars(id); err != nil {
		return err
	}
	if strings.ContainsAny(id, " \t\n\r") {
		return fmt.Errorf("must not contain whitespace")
	}
	if strings.Contains(id, "..") {
		return fmt.Errorf("must not contain path traversal (..)")
	}
	if strings.ContainsAny(id, "?#") {
		return fmt.Errorf("must not contain query parameters (? or #)")
	}
	if strings.Contains(id, "%") {
		return fmt.Errorf("must not contain percent-encoded characters")
	}
	return nil
}

// NoControlChars rejects bytes below ASCII 0x20 except tab, newline, and carriage return.
func NoControlChars(s string) error {
	for i, r := range s {
		if r < 0x20 && r != '\t' && r != '\n' && r != '\r' {
			return fmt.Errorf("contains control character at position %d (0x%02x)", i, r)
		}
	}
	return nil
}

// URL validates that a string is a valid HTTP or HTTPS URL.
func URL(u string) error {
	if u == "" {
		return fmt.Errorf("must not be empty")
	}
	if err := NoControlChars(u); err != nil {
		return err
	}
	parsed, err := url.Parse(u)
	if err != nil {
		// Only the reason: url.Error repeats the whole URL, and a URL can
		// carry a key in its query.
		if ue, ok := errors.AsType[*url.Error](err); ok {
			err = ue.Err
		}
		return fmt.Errorf("invalid URL: %w", err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return errors.New("must use the http or https scheme")
	}
	if parsed.Host == "" {
		return fmt.Errorf("must have a host")
	}
	return nil
}

// The prefixes of the keys a device may hold, each <prefix><id>_<secret>.
// A session's token has its own (sessionenv.TokenPrefix) and is never
// taken as either. A new kind of key is added here and nowhere else.
const (
	APIKeyPrefix  = "oc_key_"
	AuthKeyPrefix = "oc_auth_"
	// DeviceKeyPrefix is the key onecli login stores: a person's device.
	DeviceKeyPrefix = "oc_device_"
)

// KeyPrefixes are the prefixes of every key a device may hold.
var KeyPrefixes = [...]string{APIKeyPrefix, AuthKeyPrefix, DeviceKeyPrefix}

// APIKey validates that a string looks like a person's API key: oc_key_,
// or one of the two shapes made before keys had an id, which the server
// still reads (oc_ or oc_org_, then 64 hex characters).
func APIKey(key string) error {
	if err := keyText(key); err != nil {
		return err
	}
	if strings.HasPrefix(key, APIKeyPrefix) || olderAPIKey(key) {
		return nil
	}
	return fmt.Errorf("must start with '%s'", APIKeyPrefix)
}

// DeviceKey validates that a string looks like a device's key, the one
// onecli login stores.
func DeviceKey(key string) error {
	if err := keyText(key); err != nil {
		return err
	}
	if !strings.HasPrefix(key, DeviceKeyPrefix) {
		return fmt.Errorf("must start with '%s'", DeviceKeyPrefix)
	}
	return nil
}

// AuthKey validates that a string looks like a machine's auth key.
func AuthKey(key string) error {
	if err := keyText(key); err != nil {
		return err
	}
	if !strings.HasPrefix(key, AuthKeyPrefix) {
		return fmt.Errorf("must start with '%s'", AuthKeyPrefix)
	}
	return nil
}

// keyText is what every key must be: not empty, no control characters.
func keyText(key string) error {
	if key == "" {
		return fmt.Errorf("must not be empty")
	}
	return NoControlChars(key)
}

// olderAPIKey reports whether key has a shape made before keys had an id.
func olderAPIKey(key string) bool {
	rest, ok := strings.CutPrefix(key, "oc_")
	if !ok {
		return false
	}
	rest = strings.TrimPrefix(rest, "org_")
	if len(rest) != 64 {
		return false
	}
	for _, r := range rest {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}
