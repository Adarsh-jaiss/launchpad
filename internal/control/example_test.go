package control

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func exampleScripts(t *testing.T) []string {
	t.Helper()
	data, err := os.ReadFile("../../examples/staging-rollback.yml")
	if err != nil {
		t.Fatal(err)
	}
	var wf struct {
		Jobs map[string]struct{ Steps []struct{ Run string } }
	}
	if err = yaml.Unmarshal(data, &wf); err != nil {
		t.Fatal(err)
	}
	var scripts []string
	for _, step := range wf.Jobs["rollback"].Steps {
		scripts = append(scripts, step.Run)
	}
	if len(scripts) != 2 {
		t.Fatal("missing workflow steps")
	}
	return scripts
}

func TestExampleShellSyntax(t *testing.T) {
	if _, err := exec.LookPath("bash"); err != nil {
		t.Skip("no bash")
	}
	for _, script := range exampleScripts(t) {
		cmd := exec.CommandContext(t.Context(), "bash", "-n")
		cmd.Stdin = strings.NewReader(script)
		if result, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v", result, err)
		}
	}
}

// Exercise the exact psql block with temporary tables in a disposable test
// database. No GitHub credentials, application tables or staging URL are used.
func TestRollbackSQL(t *testing.T) {
	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL tests")
	}
	if _, err := exec.LookPath("psql"); err != nil {
		t.Skip("install psql to exercise the example")
	}
	_, script, ok := strings.Cut(exampleScripts(t)[1], "<<'SQL'\n")
	if !ok {
		t.Fatal("expected psql script")
	}
	script, _, ok = strings.Cut(script, "\nSQL\n")
	if !ok {
		t.Fatal("expected end of psql script")
	}
	script = strings.ReplaceAll(script, "public.schema_migrations", "pg_temp.schema_migrations")
	setup := `CREATE TEMP TABLE schema_migrations(version bigint PRIMARY KEY);
 INSERT INTO pg_temp.schema_migrations VALUES(41),(42);
 CREATE TEMP TABLE sample(id int);
 INSERT INTO pg_temp.sample VALUES (1);
 `
	verify := `SELECT max(version),(SELECT count(*) FROM pg_temp.sample) FROM pg_temp.schema_migrations;`
	for _, tc := range []struct{ op, current, target, down, want string }{
		{"plan", "42", "41", "SELECT 1/0;", "42|1"},
		{"apply", "42", "41", "DELETE FROM pg_temp.sample;", "41|0"},
		{"apply", "41", "40", "SELECT 1;", ""},
		{"apply", "42", "0", "SELECT 1;", ""},
		{"apply", "42", "41", "SELECT 1/0;", ""},
		{"apply", "42", "41", "DELETE FROM pg_temp.schema_migrations;", ""},
	} {
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "down.sql"), []byte(tc.down+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		cmd := exec.CommandContext(t.Context(), "psql", "-X", "-qAt", "-v", "ON_ERROR_STOP=1", "-v", "current="+tc.current, "-v", "target="+tc.target, "-v", "op="+tc.op, "-d", dsn)
		cmd.Dir = dir
		cmd.Stdin = strings.NewReader(setup + "\n" + script + "\n" + verify)
		out, err := cmd.Output()
		if (err != nil) != (tc.want == "") || strings.TrimSpace(string(out)) != tc.want {
			t.Errorf("%s %s to %s: got %q, %v", tc.op, tc.current, tc.target, out, err)
		}
	}
}
