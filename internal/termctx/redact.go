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
	regexp.MustCompile(`(^|[^A-Za-z0-9])(?:AKIA|ASIA)[0-9A-Z]{16}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9-])xox[bapr]-[A-Za-z0-9-]{10,}`),
	regexp.MustCompile(`(^|[^A-Za-z0-9_-])AIza[0-9A-Za-z_-]{35}`),
}

var (
	bearerRe = regexp.MustCompile(`(?i)\b(Bearer\s+)[A-Za-z0-9._~+/=-]{8,}`)
	basicRe  = regexp.MustCompile(`(?i)(\bAuthorization:\s*Basic\s+)[^\s'"]+`)
	jwtRe    = regexp.MustCompile(`eyJ[\w-]+\.[\w-]+\.[\w-]+`)
	// scheme://user:PASS@host — the password may not contain / or @, so a
	// plain host:port/path?x=a@b is left alone.
	urlUserRe = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://[^\s:/@]+):[^\s@/]+@`)
	pemRe     = regexp.MustCompile(`(?s)-----BEGIN ([A-Z ]*PRIVATE KEY)-----.*?(?:-----END [A-Z ]*PRIVATE KEY-----|\z)`)

	flagValue = `("[^"]*"|'[^']*'|[^\s'"]+)`
	// --password x, --token=x, --api-key x, --client-secret x ...
	longFlagRe = regexp.MustCompile(`(?i)(\s--(?:[a-z]+-)*(?:password|passwd|token|secret|api[-_]key)(?:=|[ \t]+))` + flagValue)
	// -pSECRET after mysql, mysqldump or mariadb (within the same command).
	mysqlPRe = regexp.MustCompile(`(\b(?:mysql|mysqldump|mariadb)\b[^\n|;&]*?\s-p)([^\s'"]+|"[^"]*"|'[^']*')`)
	// docker login ... -p x / --password x
	dockerPRe = regexp.MustCompile(`(\bdocker\s+login\b[^\n|;&]*?\s(?:-p|--password)(?:=|[ \t]+))` + flagValue)
	// curl -u user:PASS / --user user:PASS
	curlURe = regexp.MustCompile(`(\bcurl\b[^\n|;&]*?\s(?:-u[ \t]*|--user(?:=|[ \t]+))['"]?[^\s:'"]+:)[^\s'"]+`)
)

// assignRe matches NAME=value, NAME: value and "name": "value" (also with
// single quotes). The name is one identifier right before the separator. The
// value is a quoted string, an unclosed quote (to end of line) or a run of
// non-space characters. Whether NAME is secret-looking is decided in
// secretName.
var assignRe = regexp.MustCompile(`([A-Za-z0-9_.-]+)(["']?[ \t]*[=:][ \t]*)("[^"\n]*"|'[^'\n]*'|["'][^\n]*|[^\s"']\S*)`)

var camelRe = regexp.MustCompile(`([a-z0-9])([A-Z])`)

// secretName classifies a variable name. Some keywords are secret anywhere in
// the (lowercased) name ("PGPASSWORD", "SECRETKEY", "credentials"); "key",
// "pass" and "pwd" must be whole segments, so "monkey" and "keyboard" do not
// match. A lone PWD is the working directory, not a secret. weak is true when
// the only reason is the bare segment "key", which is common in prose.
func secretName(name string) (secret, weak bool) {
	name = strings.ToLower(camelRe.ReplaceAllString(name, "${1}_${2}"))
	for _, kw := range []string{"passw", "secret", "token", "apikey", "api_key", "passphrase", "credential", "private_key"} {
		if strings.Contains(name, kw) {
			return true, false
		}
	}
	segs := strings.FieldsFunc(name, func(r rune) bool { return r == '_' || r == '.' || r == '-' })
	for _, seg := range segs {
		switch seg {
		case "pass":
			return true, false
		case "pwd":
			if len(segs) > 1 {
				return true, false
			}
		}
	}
	for _, seg := range segs {
		if seg == "key" {
			return true, true
		}
	}
	return false, false
}

var plainWords = map[string]bool{"true": true, "false": true, "yes": true, "no": true, "null": true, "none": true}

// harmlessKeyValue reports values that are clearly not a secret for a bare
// "key" name: booleans, null and short numbers.
func harmlessKeyValue(v string) bool {
	if plainWords[strings.ToLower(v)] {
		return true
	}
	if len(v) > 6 {
		return false
	}
	for _, r := range v {
		if r < '0' || r > '9' {
			return false
		}
	}
	return v != ""
}

// Redact replaces obvious secrets in s with [REDACTED], keeping variable names.
func Redact(s string) string {
	s = pemRe.ReplaceAllString(s, "-----BEGIN ${1}-----\n"+redacted+"\n-----END ${1}-----")
	s = urlUserRe.ReplaceAllString(s, "${1}:"+redacted+"@")
	s = bearerRe.ReplaceAllString(s, "${1}"+redacted)
	s = basicRe.ReplaceAllString(s, "${1}"+redacted)
	s = jwtRe.ReplaceAllString(s, redacted)
	for _, re := range prefixPatterns {
		s = re.ReplaceAllString(s, "${1}"+redacted)
	}
	for _, re := range []*regexp.Regexp{longFlagRe, mysqlPRe, dockerPRe} {
		s = re.ReplaceAllString(s, "${1}"+redacted)
	}
	s = curlURe.ReplaceAllString(s, "${1}"+redacted)
	return redactAssignments(s)
}

// redactAssignments scans left to right. When a match's name is not secret
// the scan resumes at the match's value, so "ERROR: PASSWORD=x" and
// "Step 3: API_TOKEN=x" still find the inner assignment.
func redactAssignments(s string) string {
	var b strings.Builder
	pos := 0
	for pos < len(s) {
		m := assignRe.FindStringSubmatchIndex(s[pos:])
		if m == nil {
			break
		}
		for i := range m {
			m[i] += pos
		}
		name, sep, val := s[m[2]:m[3]], s[m[4]:m[5]], s[m[6]:m[7]]
		secret, weak := secretName(name)
		trail := ""
		if n := len(val); n > 1 && (val[n-1] == ',' || val[n-1] == ';') {
			val, trail = val[:n-1], val[n-1:]
		}
		if secret && weak {
			secret = !harmlessKeyValue(val) && keyContextOK(s, m[2], sep)
		}
		if !secret || val == redacted {
			b.WriteString(s[pos:m[6]])
			pos = m[6]
			continue
		}
		b.WriteString(s[pos:m[6]])
		b.WriteString(redacted + trail)
		pos = m[7]
	}
	b.WriteString(s[pos:])
	return b.String()
}

// keyContextOK decides whether "key: value" is a real assignment rather than
// prose ("Press any key: to continue"). With "=" or a quoted name it always
// is; with a bare ":" the name must start the line or follow { , [ (.
func keyContextOK(s string, nameStart int, sep string) bool {
	if strings.Contains(sep, "=") || strings.HasPrefix(sep, `"`) || strings.HasPrefix(sep, "'") {
		return true
	}
	line := s[strings.LastIndexByte(s[:nameStart], '\n')+1 : nameStart]
	line = strings.TrimSpace(line)
	if line == "" {
		return true
	}
	switch line[len(line)-1] {
	case '{', ',', '[', '(':
		return true
	}
	return false
}
