package ui

import "testing"

// A value a chart asks for is added to the values where it belongs: under
// the keys of its path that are there, and without touching the rest.
func TestYAMLWithPaths(t *testing.T) {
	cases := []struct{ name, in, path, want string }{
		{"empty", "", "certmanager-issuer.email", "certmanager-issuer:\n  email: \"\"\n"},
		{"only a comment", "# nothing yet\n", "a.b", "# nothing yet\na:\n  b: \"\"\n"},
		{"another key", "global:\n  edition: ce\n", "certmanager-issuer.email",
			"global:\n  edition: ce\ncertmanager-issuer:\n  email: \"\"\n"},
		{"under its parent", "global:\n    hosts:\n        domain: a.test\nrunner:\n  install: false\n", "global.hosts.externalIP",
			"global:\n    hosts:\n        externalIP: \"\"\n        domain: a.test\nrunner:\n  install: false\n"},
		{"a parent with nothing under it", "global:\nrunner:\n  install: false\n", "global.hosts.domain",
			"global:\n  hosts:\n    domain: \"\"\nrunner:\n  install: false\n"},
		{"there already", "a:\n  b: 1\n", "a.b", "a:\n  b: 1\n"},
		{"there already, empty", "a:\n  b:\n", "a.b", "a:\n  b:\n"},
		{"a key of the same name deeper is another", "x:\n  a:\n    b: 1\n", "a.b", "x:\n  a:\n    b: 1\na:\n  b: \"\"\n"},
		{"one key", "a: 1\n", "email", "a: 1\nemail: \"\"\n"},
		{"a parent that holds a value", "a: 1\n", "a.b", "a: 1\n# a.b: \"\"\n"},
		{"a parent that holds a list", "a:\n  - x\n", "a.b", "a:\n  - x\n# a.b: \"\"\n"},
		{"a quoted key", "\"a\":\n  c: 1 # one\n", "a.b", "\"a\":\n  b: \"\"\n  c: 1 # one\n"},
		{"past a block of text", "a:\n  note: |\n    b: not a key\n  c: 1\n", "a.b", "a:\n  b: \"\"\n  note: |\n    b: not a key\n  c: 1\n"},
	}
	for _, c := range cases {
		if got := yamlWithPaths(c.in, []string{c.path}); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
	// Two of one parent share it.
	if got, want := yamlWithPaths("", []string{"a.b", "a.c", " "}), "a:\n  c: \"\"\n  b: \"\"\n"; got != want {
		t.Errorf("two paths: got %q, want %q", got, want)
	}
}
