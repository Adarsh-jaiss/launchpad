package database

import (
	"regexp"
	"strings"
	"testing"
)

// Catch a malformed slug operator even when the PostgreSQL tests are skipped.
func TestServiceSlugMigration(t *testing.T) {
	sql, err := migrationsFS.ReadFile("migrations/007_services.sql")
	if err != nil {
		t.Fatal(err)
	}
	check := regexp.MustCompile(`(?i)CHECK\s*\(\s*slug\s*~\s*'([^']+)'\s*\)`).FindSubmatch(sql)
	if check == nil {
		t.Fatal("migration 007 must use PostgreSQL's ~ operator for the slug check")
	}
	slug := regexp.MustCompile(string(check[1]))
	for _, valid := range []string{"a", "payments-api", "a" + strings.Repeat("0", 62)} {
		if !slug.MatchString(valid) {
			t.Errorf("slug check rejected %q", valid)
		}
	}
	for _, invalid := range []string{"", "Api", "1api", "a/b", strings.Repeat("a", 64)} {
		if slug.MatchString(invalid) {
			t.Errorf("slug check accepted %q", invalid)
		}
	}
}
