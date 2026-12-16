package gateway

import (
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"
)

// The limits of a client entry (contract v1, section 3 and 6).
const (
	defaultDailyLimit = 300
	maxDailyLimit     = 5000
	minSecretLength   = 16 // the only gate in front of the provider key, and port 8099 is open to every add-on
	maxContextRunes   = 500
)

var clientName = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,40}$`)

// Client is one entry of the clients option: an add-on that may call the
// gateway with its own secret, profile, daily limit and request log.
type Client struct {
	Name         string `json:"name"`
	Secret       string `json:"secret"`
	Profile      string `json:"profile"`
	Context      string `json:"context"`     // the installer's own words for the instruction text
	DailyLimit   int    `json:"daily_limit"` // 0 means the default 300 once loaded
	ShowRequests bool   `json:"show_requests"`
}

// String never holds the secret or the context text, so a log line or %v of a
// Client is safe.
func (c Client) String() string {
	return fmt.Sprintf("name=%s profile=%s daily_limit=%d show_requests=%t context=%s",
		c.Name, c.Profile, c.DailyLimit, c.ShowRequests, set(c.Context))
}

// GoString makes %#v safe too.
func (c Client) GoString() string { return c.String() }

// validateClients checks the clients option. An error names the option path
// (clients[1].secret), never its value.
func validateClients(cs []Client) error {
	names := make(map[string]bool, len(cs))
	secrets := make(map[string]bool, len(cs))
	for i, c := range cs {
		bad := func(field, why string) error { return fmt.Errorf("clients[%d].%s %s", i, field, why) }
		switch {
		case !clientName.MatchString(c.Name):
			return bad("name", "must be 1 to 40 characters from A-Z, a-z, 0-9, _, . and -")
		case names[strings.ToLower(c.Name)]:
			return bad("name", "is used by another client (names are compared ignoring case)")
		case utf8.RuneCountInString(c.Secret) < minSecretLength:
			return bad("secret", fmt.Sprintf("must have at least %d characters: use a long random text", minSecretLength))
		case secrets[c.Secret]:
			return bad("secret", "is used by another client: give each client its own")
		case !knownProfile(c.Profile):
			return bad("profile", "is not a profile of this gateway")
		case utf8.RuneCountInString(c.Context) > maxContextRunes:
			return bad("context", fmt.Sprintf("must have at most %d characters", maxContextRunes))
		case c.DailyLimit < 1 || c.DailyLimit > maxDailyLimit:
			return bad("daily_limit", fmt.Sprintf("must be between 1 and %d", maxDailyLimit))
		}
		names[strings.ToLower(c.Name)], secrets[c.Secret] = true, true
	}
	return nil
}

func knownProfile(name string) bool {
	_, ok := LookupProfile(name)
	return ok
}
