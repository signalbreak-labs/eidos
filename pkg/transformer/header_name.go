package transformer

import (
	"strings"
)

// IsHeaderName reports whether name is a valid HTTP field name (a token, see
// RFC 9110, section 5.6.2). Go refuses to send requests with other ones, so a
// request that succeeds cannot have them.
func IsHeaderName(name string) bool {
	return name != "" && strings.IndexFunc(name, func(r rune) bool {
		letterOrDigit := 'a' <= r && r <= 'z' || 'A' <= r && r <= 'Z' || '0' <= r && r <= '9'
		return !letterOrDigit && !strings.ContainsRune("!#$%&'*+-.^_`|~", r)
	}) < 0
}
