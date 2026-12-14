package main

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
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := joinCommand(c.argv); got != c.want {
				t.Fatalf("joinCommand(%q) = %q, want %q", c.argv, got, c.want)
			}
		})
	}
}
