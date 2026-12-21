package provider

import (
	"fmt"
	"strings"
)

// Compound IDs join a user name and a second name with "/". Neither part may
// contain "/": user and policy names are limited to letters, digits, and
// _+=,.@-, and access key IDs to letters and digits. So the encoding is
// reversible without escaping, and splitID rejects anything else.
const idSeparator = "/"

func joinID(user, name string) string { return user + idSeparator + name }

// splitID parses "<userName>/<second>", validating both parts.
func splitID(id, second string, validUser, validSecond func(string) error) (string, string, error) {
	user, name, ok := strings.Cut(id, idSeparator)
	if !ok || strings.Contains(name, idSeparator) {
		return "", "", fmt.Errorf("invalid ID %q: expected <userName>/<%s>", id, second)
	}
	if err := validUser(user); err != nil {
		return "", "", fmt.Errorf("invalid ID %q: %w", id, err)
	}
	if err := validSecond(name); err != nil {
		return "", "", fmt.Errorf("invalid ID %q: %w", id, err)
	}
	return user, name, nil
}
