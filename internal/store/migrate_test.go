package store

import (
	"context"
	"strings"
	"testing"
	"testing/fstest"
)

func file(sql string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(sql)} }

func appliedVersions(t *testing.T, s *Store) []int {
	t.Helper()
	rows, err := s.write.QueryContext(t.Context(),
		"SELECT version FROM schema_migrations ORDER BY version")
	if err != nil {
		t.Fatalf("query schema_migrations: %v", err)
	}
	defer rows.Close()
	var versions []int
	for rows.Next() {
		var v int
		if err := rows.Scan(&v); err != nil {
			t.Fatalf("scan: %v", err)
		}
		versions = append(versions, v)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("rows: %v", err)
	}
	return versions
}

func tableExists(t *testing.T, s *Store, name string) bool {
	t.Helper()
	var count int
	err := s.write.QueryRowContext(t.Context(),
		"SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = ?", name).Scan(&count)
	if err != nil {
		t.Fatalf("query sqlite_master: %v", err)
	}
	return count == 1
}

func TestMigrateAppliesInNumericOrder(t *testing.T) {
	s, _ := openTemp(t)
	// 10 depends on 2; a string sort would run "10_" before "2_" and fail.
	migrations := fstest.MapFS{
		"2_create_a.sql": file("CREATE TABLE a (id INTEGER PRIMARY KEY);"),
		// ALTER fails if a doesn't exist yet (unlike REFERENCES, which SQLite checks lazily).
		"10_alter_a.sql": file("ALTER TABLE a ADD COLUMN note TEXT;"),
		"1_create_c.sql": file("CREATE TABLE c (x INTEGER);"),
	}

	if err := s.Migrate(context.Background(), migrations); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	got := appliedVersions(t, s)
	want := []int{1, 2, 10}
	if len(got) != len(want) {
		t.Fatalf("applied = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("applied = %v, want %v", got, want)
		}
	}
}

func TestMigrateRerunIsNoOp(t *testing.T) {
	s, _ := openTemp(t)
	migrations := fstest.MapFS{"1_create_a.sql": file("CREATE TABLE a (x INTEGER);")}
	ctx := context.Background()

	if err := s.Migrate(ctx, migrations); err != nil {
		t.Fatalf("first Migrate: %v", err)
	}
	// A second run would fail with "table a already exists" if it re-applied.
	if err := s.Migrate(ctx, migrations); err != nil {
		t.Fatalf("second Migrate: %v", err)
	}
	if got := appliedVersions(t, s); len(got) != 1 {
		t.Fatalf("applied = %v, want [1]", got)
	}
}

func TestMigrateAppliesMultiStatementFile(t *testing.T) {
	s, _ := openTemp(t)
	migrations := fstest.MapFS{"1_init.sql": file(`
		CREATE TABLE a (x INTEGER);
		CREATE TABLE b (y INTEGER);
		INSERT INTO a (x) VALUES (1);
	`)}

	if err := s.Migrate(context.Background(), migrations); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	if !tableExists(t, s, "a") || !tableExists(t, s, "b") {
		t.Fatal("not every statement in the file was applied")
	}
	var count int
	if err := s.write.QueryRowContext(t.Context(),
		"SELECT count(*) FROM a").Scan(&count); err != nil || count != 1 {
		t.Fatalf("row count = %d, err = %v; want 1 row", count, err)
	}
}

func TestMigrateFailureRollsBackOnlyThatMigration(t *testing.T) {
	s, _ := openTemp(t)
	migrations := fstest.MapFS{
		"1_good.sql": file("CREATE TABLE a (x INTEGER);"),
		// First statement succeeds, second fails: the whole file must roll back.
		"2_bad.sql":   file("CREATE TABLE b (y INTEGER); NOT VALID SQL;"),
		"3_after.sql": file("CREATE TABLE c (z INTEGER);"),
	}

	err := s.Migrate(context.Background(), migrations)
	if err == nil {
		t.Fatal("Migrate succeeded, want error from 2_bad.sql")
	}
	if !strings.Contains(err.Error(), "2_bad.sql") {
		t.Errorf("error %q doesn't name the failing file", err)
	}
	if got := appliedVersions(t, s); len(got) != 1 || got[0] != 1 {
		t.Errorf("applied = %v, want [1]", got)
	}
	if tableExists(t, s, "b") {
		t.Error("table b exists; failed migration was not rolled back")
	}
	if tableExists(t, s, "c") {
		t.Error("table c exists; migrations continued after a failure")
	}
}

func TestMigrateRejectsBadFileNames(t *testing.T) {
	tests := map[string]fstest.MapFS{
		"no number":        {"create_a.sql": file("SELECT 1;")},
		"not sql":          {"1_create_a.txt": file("SELECT 1;")},
		"zero version":     {"0_create_a.sql": file("SELECT 1;")},
		"no name":          {"1.sql": file("SELECT 1;")},
		"uppercase name":   {"1_Create.sql": file("SELECT 1;")},
		"subdirectory":     {"sub/1_create_a.sql": file("SELECT 1;")},
		"duplicate number": {"1_a.sql": file("SELECT 1;"), "01_b.sql": file("SELECT 1;")},
	}
	for name, migrations := range tests {
		t.Run(name, func(t *testing.T) {
			s, _ := openTemp(t)
			if err := s.Migrate(context.Background(), migrations); err == nil {
				t.Fatal("Migrate succeeded, want error")
			}
			// Validation happens before the database is touched at all.
			if tableExists(t, s, "schema_migrations") {
				t.Error("schema_migrations created despite an invalid file name")
			}
		})
	}
}

// Guards against running an old binary on a database a newer binary has already migrated.
func TestMigrateRejectsUnknownAppliedVersion(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	newer := fstest.MapFS{
		"1_a.sql": file("CREATE TABLE a (x INTEGER);"),
		"2_b.sql": file("CREATE TABLE b (x INTEGER);"),
	}
	if err := s.Migrate(ctx, newer); err != nil {
		t.Fatalf("Migrate newer: %v", err)
	}

	older := fstest.MapFS{"1_a.sql": file("CREATE TABLE a (x INTEGER);")}
	if err := s.Migrate(ctx, older); err == nil {
		t.Fatal("Migrate with older migration set succeeded, want error")
	}
}

// Another process (e.g. `dradis enroll` while the server starts) may apply a migration between
// our read of schema_migrations and our transaction. The re-check inside the transaction must
// skip it rather than run it twice.
func TestApplySkipsVersionRecordedConcurrently(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	initial := fstest.MapFS{"1_a.sql": file("CREATE TABLE a (x INTEGER);")}
	if err := s.Migrate(ctx, initial); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	m := migration{version: 1, fileName: "1_a.sql", sql: "CREATE TABLE a (x INTEGER);"}
	if err := s.apply(ctx, m); err != nil {
		t.Fatalf("apply of already-recorded version: %v", err)
	}
}

// Editing a migration after it has run means the database no longer matches what the file
// says; refusing to start surfaces that instead of letting schemas drift apart silently.
func TestMigrateRejectsEditedAppliedMigration(t *testing.T) {
	s, _ := openTemp(t)
	ctx := context.Background()
	initial := fstest.MapFS{"1_a.sql": file("CREATE TABLE a (x INTEGER);")}
	if err := s.Migrate(ctx, initial); err != nil {
		t.Fatalf("Migrate: %v", err)
	}

	edited := fstest.MapFS{"1_a.sql": file("CREATE TABLE a (x INTEGER, y TEXT);")}
	err := s.Migrate(ctx, edited)
	if err == nil {
		t.Fatal("Migrate with an edited applied migration succeeded, want error")
	}
	if !strings.Contains(err.Error(), "1_a.sql") {
		t.Errorf("error %q doesn't name the edited file", err)
	}
}

func TestMigrateRecordsChecksum(t *testing.T) {
	s, _ := openTemp(t)
	const body = "CREATE TABLE a (x INTEGER);"
	if err := s.Migrate(context.Background(), fstest.MapFS{"1_a.sql": file(body)}); err != nil {
		t.Fatalf("Migrate: %v", err)
	}
	var got string
	row := s.write.QueryRowContext(t.Context(),
		"SELECT checksum FROM schema_migrations WHERE version = 1")
	if err := row.Scan(&got); err != nil {
		t.Fatalf("read checksum: %v", err)
	}
	// From `printf '%s' 'CREATE TABLE a (x INTEGER);' | shasum -a 256`.
	const want = "038a26bc41bee121077edb6515a0d0d125d48b83120e525a0a93fa4112edd1f2"
	if got != want {
		t.Fatalf("checksum = %q, want %q", got, want)
	}
}
