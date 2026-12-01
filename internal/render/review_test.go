package render

import (
	"strings"
	"testing"

	"github.com/cli-agent/cli-agent/internal/event"
)

func TestToolSummaryOneLine(t *testing.T) {
	sum := "cat <<EOF > f.txt\n\tline one\r\n\n  line two\nEOF"
	got := run(false, event.Tool{Name: "Bash", Summary: sum})
	if want := "  ⚙ Bash cat <<EOF > f.txt line one line two EOF\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	got = run(true, event.Tool{Name: "Bash", Summary: "a\nb"})
	if want := dim + "  ⚙ Bash a b" + reset + "\n"; got != want {
		t.Errorf("got %q want %q", got, want)
	}
	got = run(false, event.Tool{Name: "T", Summary: strings.Repeat("x\n", 200)})
	if strings.Count(got, "\n") != 1 {
		t.Errorf("multi-line: %q", got)
	}
}

func TestTruncationTotal120(t *testing.T) {
	got := run(false, event.Tool{Name: "T", Summary: strings.Repeat("a", 121)})
	want := "  ⚙ T " + strings.Repeat("a", 119) + "…\n"
	if got != want {
		t.Errorf("got %q", got)
	}
	if n := len([]rune(strings.TrimSuffix(strings.TrimPrefix(got, "  ⚙ T "), "\n"))); n != 120 {
		t.Errorf("summary runes = %d", n)
	}
	got = run(false, event.Tool{Name: "T", Summary: strings.Repeat("a  ", 100)})
	if !strings.Contains(got, "a a a") || strings.Contains(got, "  a") {
		t.Errorf("got %q", got)
	}
}

func checkAllSplits(t *testing.T, color bool, src, want string) {
	t.Helper()
	if got := run(color, texts(src)...); got != want {
		t.Errorf("whole: got %q want %q", got, want)
	}
	for i := 0; i <= len(src); i++ {
		if got := run(color, texts(src[:i], src[i:])...); got != want {
			t.Fatalf("split %d: got %q want %q", i, got, want)
		}
	}
	var bw []string
	for i := 0; i < len(src); i++ {
		bw = append(bw, src[i:i+1])
	}
	if got := run(color, texts(bw...)...); got != want {
		t.Errorf("bytewise: got %q want %q", got, want)
	}
}

func TestIndentedFencesDimmed(t *testing.T) {
	src := "- item\n   ```bash\n   echo hi\n   ```\nafter\n"
	want := "- item\n" + dim + "   ```bash" + reset + "\n" + dim + "   echo hi" + reset + "\n" + dim + "   ```" + reset + "\nafter\n"
	checkAllSplits(t, true, src, want)
	checkAllSplits(t, true, "\t```\nx\n\t```\n", dim+"\t```"+reset+"\n"+dim+"x"+reset+"\n"+dim+"\t```"+reset+"\n")
	deep := "         ```\nplain\n" // 9 columns: not held back as a fence
	checkAllSplits(t, true, deep, deep)
	checkAllSplits(t, true, "  hello\n", "  hello\n")
}

func TestFenceRules(t *testing.T) {
	d := func(s string) string { return dim + s + reset + "\n" }
	tests := []struct{ name, src, want string }{
		{"info with backtick is not a fence", "```js x```\ncode\nafter\n", "```js x```\ncode\nafter\n"},
		{"tilde fence", "~~~py\nx\n~~~\nz\n", d("~~~py") + d("x") + d("~~~") + "z\n"},
		{"tilde info may hold backticks", "~~~ a`b\nx\n~~~\n", d("~~~ a`b") + d("x") + d("~~~")},
		{"longer fence contains shorter", "````\n```\nx\n```\n````\nz\n", d("````") + d("```") + d("x") + d("```") + d("````") + "z\n"},
		{"closer must match char", "```\n~~~\nx\n```\ny\n", d("```") + d("~~~") + d("x") + d("```") + "y\n"},
		{"closer longer ok", "```\nx\n`````\ny\n", d("```") + d("x") + d("`````") + "y\n"},
		{"closer shorter is content", "````\nx\n```\ny\n", d("````") + d("x") + d("```") + d("y")},
		{"closer with info is content", "```\nx\n``` go\ny\n```\nz\n", d("```") + d("x") + d("``` go") + d("y") + d("```") + "z\n"},
		{"two backticks inline line", "``b``\nx\n", "``b``\nx\n"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) { checkAllSplits(t, true, tc.src, tc.want) })
	}
}

func TestDeniedEmptyPrintsNothing(t *testing.T) {
	if got := run(false, event.Denied{}); got != "" {
		t.Errorf("got %q", got)
	}
	if got := run(true, event.Denied{Tools: []string{}}); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestErrorTrailingNewlines(t *testing.T) {
	if got := run(false, event.Error{Msg: "boom\n\n"}); got != "✗ boom\n" {
		t.Errorf("got %q", got)
	}
	if got := run(true, event.Error{Msg: "boom\r\n"}); got != red+"✗ boom"+reset+"\n" {
		t.Errorf("got %q", got)
	}
}

func TestSanitizeText(t *testing.T) {
	tests := []struct{ name, in, want string }{
		{"osc52 bel", "a\x1b]52;c;SGVsbG8=\x07b", "ab"},
		{"osc52 st", "a\x1b]52;c;SGVsbG8=\x1b\\b", "ab"},
		{"osc title c1 st", "a\x1b]0;evil\u009cb", "ab"},
		{"clear screen", "a\x1b[2Jb", "ab"},
		{"csi color", "\x1b[31mred\x1b[0m", "red"},
		{"csi with intermediates", "a\x1b[?25lb", "ab"},
		{"esc charset", "a\x1b(Bb", "ab"},
		{"esc single", "a\x1bcb", "ab"},
		{"c1 csi", "a\u009b2Jb", "ab"},
		{"c1 other", "a\u0085\u0091b", "ab"},
		{"dcs", "a\x1bPqsixel\x1b\\b", "ab"},
		{"c0", "a\x00\x07\x08\x0b\x0c\x0e\x7fb", "ab"},
		{"keeps nl tab cr", "a\n\tb\r\n", "a\n\tb\r\n"},
		{"vietnamese", "xin chào Việt Nam", "xin chào Việt Nam"},
		{"emoji cjk", "ok ✅ 👨‍👩‍👧 世界 こんにちは", "ok ✅ 👨‍👩‍👧 世界 こんにちは"},
		{"esc then newline keeps newline", "a\x1b\nb", "a\nb"},
		{"unterminated csi stops at newline", "a\x1b[12\nb", "a\nb"},
		{"esc inside csi restarts", "a\x1b[1\x1b[2Jb", "ab"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			want := tc.want
			if !strings.HasSuffix(want, "\n") {
				want += "\n"
			}
			checkAllSplits(t, false, tc.in, want)
		})
	}
}

func TestSanitizeOtherFields(t *testing.T) {
	evil := "\x1b]52;c;QQ==\x07\x1b[2J"
	if got := run(false, event.Tool{Name: "Ba" + evil + "sh", Summary: "l" + evil + "s\x07"}); got != "  ⚙ Bash ls\n" {
		t.Errorf("tool: %q", got)
	}
	if got := run(false, event.Error{Msg: "bo" + evil + "om"}); got != "✗ boom\n" {
		t.Errorf("error: %q", got)
	}
	if got := run(false, event.Denied{Tools: []string{"Wr" + evil + "ite"}}); !strings.Contains(got, "(Write)") || strings.Contains(got, "\x1b") {
		t.Errorf("denied: %q", got)
	}
	if got := run(true, event.Tool{Name: "Bash", Summary: evil}); got != dim+"  ⚙ Bash"+reset+"\n" {
		t.Errorf("colour tool: %q", got)
	}
}

func TestSanitizeSplitUTF8Rune(t *testing.T) {
	// C1 CSI U+009B is bytes C2 9B; split between them.
	if got := run(false, texts("a\xc2", "\x9b2Jb")...); got != "ab\n" {
		t.Errorf("got %q", got)
	}
	if got := run(false, texts("ch\xc3", "\xa0o")...); got != "chào\n" {
		t.Errorf("got %q", got)
	}
}

func TestSanitizeNoStateLeakAcrossFields(t *testing.T) {
	got := run(false, event.Tool{Name: "T", Summary: "x\x1b]52;c;"}, event.Text{S: "hello"})
	if got != "  ⚙ T x\nhello\n" {
		t.Errorf("got %q", got)
	}
}
