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
		// bypasses: the name must be found even after another "name: " prefix
		{"error prefix", "ERROR: PASSWORD=hunter2", "ERROR: PASSWORD=[REDACTED]"},
		{"step prefix", "Step 3: API_TOKEN=abc123", "Step 3: API_TOKEN=[REDACTED]"},
		{"env prefix", "env: API_TOKEN=abc123 make", "env: API_TOKEN=[REDACTED] make"},
		// URLs
		{"url userinfo", "git clone https://bob:s3cret@github.com/x/y", "git clone https://bob:[REDACTED]@github.com/x/y"},
		{"database url", "DATABASE_URL=postgres://u:pw@db:5432/app", "DATABASE_URL=postgres://u:[REDACTED]@db:5432/app"},
		{"url no userinfo", "http://localhost:8080/path", "http://localhost:8080/path"},
		{"url at in query", "http://host:8080/a?b=c@d", "http://host:8080/a?b=c@d"},
		// PEM
		{"pem", "x\n-----BEGIN RSA PRIVATE KEY-----\nMIIabc\ndef\n-----END RSA PRIVATE KEY-----\ny",
			"x\n-----BEGIN RSA PRIVATE KEY-----\n[REDACTED]\n-----END RSA PRIVATE KEY-----\ny"},
		{"pem truncated", "-----BEGIN PRIVATE KEY-----\nMIIabc\ndef", "-----BEGIN PRIVATE KEY-----\n[REDACTED]\n-----END PRIVATE KEY-----"},
		{"public pem kept", "-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----", "-----BEGIN CERTIFICATE-----\nabc\n-----END CERTIFICATE-----"},
		// JWT, basic auth, aws temp
		{"jwt", "t=eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abc-_DEF123", "t=[REDACTED]"},
		{"basic header", "Authorization: Basic dXNlcjpwYXNz", "Authorization: Basic [REDACTED]"},
		{"basic header quoted", "curl -H 'Authorization: Basic dXNlcjpwYXNz'", "curl -H 'Authorization: Basic [REDACTED]'"},
		{"asia", "id ASIAIOSFODNN7EXAMPLE end", "id [REDACTED] end"},
		// flags
		{"--password=", "app --password=hunter2 run", "app --password=[REDACTED] run"},
		{"--password space", "app --password hunter2 run", "app --password [REDACTED] run"},
		{"--passwd", "app --passwd hunter2", "app --passwd [REDACTED]"},
		{"--token", "gh --token abc123", "gh --token [REDACTED]"},
		{"--secret=", "app --secret=abc", "app --secret=[REDACTED]"},
		{"--api-key", "app --api-key abc", "app --api-key [REDACTED]"},
		{"--password-stdin", "docker login --password-stdin", "docker login --password-stdin"},
		{"mysql -p", "mysql -u root -phunter2 mydb", "mysql -u root -p[REDACTED] mydb"},
		{"mysqldump -p", "mysqldump -pS3 db > x.sql", "mysqldump -p[REDACTED] db > x.sql"},
		{"mariadb -p", "mariadb -h x -pabc", "mariadb -h x -p[REDACTED]"},
		{"mysql -p prompt", "mysql -u root -p mydb", "mysql -u root -p mydb"},
		{"other -p", "ssh -p2222 host", "ssh -p2222 host"},
		{"mkdir -p", "mkdir -pv a/b", "mkdir -pv a/b"},
		{"docker login -p", "docker login -u me -p hunter2 reg.io", "docker login -u me -p [REDACTED] reg.io"},
		{"docker login --password", "docker login --password hunter2 reg.io", "docker login --password [REDACTED] reg.io"},
		{"docker run -p", "docker run -p 8080:80 nginx", "docker run -p 8080:80 nginx"},
		{"curl -u", "curl -u bob:hunter2 https://x", "curl -u bob:[REDACTED] https://x"},
		{"curl --user", "curl --user bob:hunter2 https://x", "curl --user bob:[REDACTED] https://x"},
		{"curl -u quoted", "curl -u 'bob:hunter2' https://x", "curl -u 'bob:[REDACTED]' https://x"},
		{"curl -u no pass", "curl -u bob https://x", "curl -u bob https://x"},
		// name matching
		{"PGPASSWORD", "PGPASSWORD=abc psql", "PGPASSWORD=[REDACTED] psql"},
		{"MYSQL_PWD", "MYSQL_PWD=abc", "MYSQL_PWD=[REDACTED]"},
		{"DB_PASS", "DB_PASS=abc", "DB_PASS=[REDACTED]"},
		{"SECRETKEY", "SECRETKEY=abc", "SECRETKEY=[REDACTED]"},
		{"passphrase", "passphrase=abc", "passphrase=[REDACTED]"},
		{"credentials", "credentials=abc", "credentials=[REDACTED]"},
		{"private_key", "PRIVATE_KEY=abc", "PRIVATE_KEY=[REDACTED]"},
		{"apikey", "apikey=abc", "apikey=[REDACTED]"},
		{"OLDPWD", "OLDPWD=/tmp", "OLDPWD=/tmp"},
		{"compass", "compass=north", "compass=north"},
		// separators and value shapes
		{"python dict", "{'password': 'x y', 'user': 'bob'}", "{'password': [REDACTED], 'user': 'bob'}"},
		{"trailing comma", "TOKEN=abc123,", "TOKEN=[REDACTED],"},
		{"trailing semicolon", "export TOKEN=abc123; ls", "export TOKEN=[REDACTED]; ls"},
		{"unclosed quote", "TOKEN=\"abc def\nnext", "TOKEN=[REDACTED]\nnext"},
		{"value with equals", "TOKEN=a=b==", "TOKEN=[REDACTED]"},
		// bare "key" false positives
		{"press any key", "Press any key: to continue", "Press any key: to continue"},
		{"key true", "key=true", "key=true"},
		{"key no", "key: no", "key: no"},
		{"key null", "KEY=null", "KEY=null"},
		{"key numeric", "key=12345", "key=12345"},
		{"key long numeric", "key=1234567", "key=[REDACTED]"},
		{"key yaml line start", "  key: abc123", "  key: [REDACTED]"},
		{"key json", `{"key": "abc123"}`, `{"key": [REDACTED]}`},
		{"url key param", "https://x.io/a?key=abc123&b=1", "https://x.io/a?key=[REDACTED]"},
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
