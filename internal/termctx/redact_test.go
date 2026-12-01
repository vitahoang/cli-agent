package termctx

import "testing"

func TestRedact(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"env token", "FOO_TOKEN=abc123", "FOO_TOKEN=[REDACTED]"},
		{"export", "export API_KEY=abc123", "export API_KEY=[REDACTED]"},
		{"lowercase name", "db_password=hunter2", "db_password=[REDACTED]"},
		{"passwd", "MYSQL_PASSWD=x", "MYSQL_PASSWD=[REDACTED]"},
		{"secret quoted", `CLIENT_SECRET="a b c"`, `CLIENT_SECRET=[REDACTED]`},
		{"yaml", "api_key: abc123", "api_key: [REDACTED]"},
		{"json", `{"password": "hunter2", "user": "bob"}`, `{"password": [REDACTED], "user": "bob"}`},
		{"camel", `"accessToken": "xyz"`, `"accessToken": [REDACTED]`},
		{"bare KEY", "KEY=abc", "KEY=[REDACTED]"},
		{"auth header", "Authorization: Bearer abcdef123456", "Authorization: Bearer [REDACTED]"},
		{"bearer", "curl -H 'x: Bearer abcdef123456'", "curl -H 'x: Bearer [REDACTED]'"},
		{"anthropic", "key is sk-ant-api03-abcdefghijklmnop_QRS", "key is [REDACTED]"},
		{"openai proj", "sk-proj-abcdefghijklmnopqrstuv", "[REDACTED]"},
		{"openai", "use sk-abcdefghijklmnopqrstuvwx now", "use [REDACTED] now"},
		{"ghp", "ghp_abcdefghijklmnopqrstuvwxyz0123456789", "[REDACTED]"},
		{"gho", "x gho_abcdefghijklmnopqrstuvwxyz0123456789", "x [REDACTED]"},
		{"ghs", "ghs_abcdefghijklmnopqrstuvwxyz0123456789", "[REDACTED]"},
		{"github pat", "github_pat_11ABCDEFG0abcdefghijkl_mnopqrstuv", "[REDACTED]"},
		{"aws", "id AKIAIOSFODNN7EXAMPLE end", "id [REDACTED] end"},
		{"slack", "xoxb-1234567890-abcdefghij", "[REDACTED]"},
		{"google", "AIzaSyA1234567890abcdefghijklmnopqrstuv", "[REDACTED]"},
		{"multiline", "ok\nFOO_TOKEN=a\nfine", "ok\nFOO_TOKEN=[REDACTED]\nfine"},
		// must stay untouched
		{"pwd", "PWD=/home/user", "PWD=/home/user"},
		{"monkey", "monkey=banana", "monkey=banana"},
		{"task-sk", "task-sk-1", "task-sk-1"},
		{"short sk", "sk-short", "sk-short"},
		{"git sha", "commit 3f786850e387550fdab836ed7e6dc881de23001b", "commit 3f786850e387550fdab836ed7e6dc881de23001b"},
		{"sentence", "the token expired, please log in again", "the token expired, please log in again"},
		{"keyboard", "keyboard=us", "keyboard=us"},
		{"plain", "ls -la", "ls -la"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			if got := Redact(tc.in); got != tc.want {
				t.Errorf("Redact(%q)\n got %q\nwant %q", tc.in, got, tc.want)
			}
		})
	}
}
