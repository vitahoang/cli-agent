package termctx

import (
	"regexp"
	"strings"
)

const redacted = "[REDACTED]"

// Key prefixes with a recognisable shape. Group 1 is the left boundary so
// that e.g. "task-sk-1" is not mistaken for an OpenAI key.
var prefixPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])sk-ant-[A-Za-z0-9_-]{10,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])sk-proj-[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])sk-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_])gh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_])github_pat_[A-Za-z0-9_]{20,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9])AKIA[0-9A-Z]{16}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9-])xox[bapr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])AIza[0-9A-Za-z_-]{35}`),
}

var bearerRe = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)

// assignRe matches NAME=value, NAME: value and "name": "value". Whether NAME
// is secret-looking is decided in isSecretName.
var assignRe = regexp.MustCompile(`([A-Za-z0-9_.-]+)("?\s*[=:]\s*)("[^"\n]*"|'[^'\n]*'|[^\s"',;]+)`)

var camelRe = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// isSecretName reports whether a variable name looks like it holds a secret.
// The keyword must be a whole segment (split on _ . - and camelCase), so
// "monkey" and "keyboard" do not match while "FOO_TOKEN", "accessToken" and
// "KEY" do. PWD is deliberately not a keyword: it is the working directory.
func isSecretName(name string) bool {
	name = camelRe.ReplaceAllString(name, "${1}_${2}")
	for _, seg := range strings.FieldsFunc(strings.ToLower(name), func(r rune) bool {
		return r == '_' || r == '.' || r == '-'
	}) {
		switch seg {
		case "key", "token", "secret", "password", "passwd", "apikey":
			return true
		}
	}
	return false
}

// Redact replaces obvious secrets in s with [REDACTED], keeping variable names.
func Redact(s string) string {
	for _, re := range prefixPatterns {
		s = re.ReplaceAllString(s, "${1}"+redacted)
	}
	s = bearerRe.ReplaceAllString(s, "${1}"+redacted)
	return assignRe.ReplaceAllStringFunc(s, func(m string) string {
		sub := assignRe.FindStringSubmatch(m)
		if !isSecretName(sub[1]) || sub[3] == redacted {
			return m
		}
		return sub[1] + sub[2] + redacted
	})
}
