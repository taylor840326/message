package message

import "testing"

func TestJoinCommand(t *testing.T) {
	cases := []struct {
		name string
		argv []string
		want string
	}{
		{"plain", []string{"make", "-j8"}, "make -j8"},
		{"space", []string{"echo", "hello world"}, "echo 'hello world'"},
		{"empty", []string{"echo", ""}, "echo ''"},
		{"single quote", []string{"echo", "it's"}, `echo 'it'\''s'`},
		{"shell meta", []string{"sh", "-c", "echo hi; exit 1"}, `sh -c 'echo hi; exit 1'`},
		{"path", []string{"/usr/local/bin/tool", "--flag=1"}, "/usr/local/bin/tool --flag=1"},
		{"no args", nil, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := JoinCommand(c.argv); got != c.want {
				t.Fatalf("JoinCommand(%q) = %q, want %q", c.argv, got, c.want)
			}
		})
	}
}

func TestShellQuote(t *testing.T) {
	cases := map[string]string{
		"":           "''",
		"simple":     "simple",
		"a b":        "'a b'",
		"it's":       `'it'\''s'`,
		"$HOME":      "'$HOME'",
		"a;b":        "'a;b'",
		"a=b,c:d":    "a=b,c:d",
		"_@%+=:,./-": "_@%+=:,./-",
	}
	for in, want := range cases {
		if got := ShellQuote(in); got != want {
			t.Fatalf("ShellQuote(%q) = %q, want %q", in, got, want)
		}
	}
}
