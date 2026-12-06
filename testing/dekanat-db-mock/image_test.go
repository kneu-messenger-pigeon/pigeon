package main

import (
	"bytes"
	"database/sql"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	_ "github.com/nakagami/firebirdsql"
)

// The DSN format pigeon-deploy services and integration tests use: the database is
// referenced by the relative name dekanat.fdb, which the server must resolve into /firebird/data.
const dsnFormat = "sysdba:test@%s/dekanat.fdb?charset=UTF8&auth_plugin_name=Srp"

const healthTimeout = 60 * time.Second

var (
	createTableRegexp = regexp.MustCompile(`(?im)^\s*CREATE\s+TABLE\s+(\w+)`)
	insertIntoRegexp  = regexp.MustCompile(`(?im)^\s*INSERT\s+INTO\s+(\w+)`)
)

// TestImage builds the image and checks it the way pigeon-deploy uses it:
// the container becomes healthy, a client connects to dekanat.fdb
// and the database holds every table and row from schema/*.sql.
func TestImage(t *testing.T) {
	requireDocker(t)
	readBuildContext(t)

	image := fmt.Sprintf("dekanat-db-mock:test-%d", time.Now().UnixNano())
	docker(t, "build", "--tag", image, ".")
	t.Cleanup(func() { _ = exec.Command("docker", "rmi", "--force", image).Run() })

	container := docker(t, "run", "--detach",
		"--publish", "127.0.0.1::3050",
		"--env", "ISC_PASSWORD=test",
		"--health-start-period", "20s",
		"--health-interval", "1s",
		"--health-retries", "3",
		image,
	)
	t.Cleanup(func() {
		if t.Failed() {
			logs, _ := exec.Command("docker", "logs", container).CombinedOutput()
			t.Logf("container logs:\n%s", logs)
		}
		_ = exec.Command("docker", "rm", "--force", container).Run()
	})

	if status := waitForHealth(t, container); status != "healthy" {
		healthLog, _ := exec.Command("docker", "inspect", "--format", "{{json .State.Health.Log}}", container).CombinedOutput()
		t.Fatalf("container health status is %q, expected \"healthy\"; healthcheck log: %s", status, healthLog)
	}

	address := strings.Split(docker(t, "port", container, "3050/tcp"), "\n")[0]
	db, err := sql.Open("firebirdsql", fmt.Sprintf(dsnFormat, address))
	if err != nil {
		t.Fatalf("open database: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	if err = db.Ping(); err != nil {
		t.Fatalf("connect to dekanat.fdb: %v", err)
	}

	existingTables := userTables(t, db)
	expectedTables, expectedRows := parseSchema(t)
	if len(expectedTables) == 0 {
		t.Fatal("no CREATE TABLE statements found in schema/*.sql")
	}

	for _, table := range expectedTables {
		if !existingTables[table] {
			t.Errorf("table %s from schema/*.sql does not exist in dekanat.fdb", table)
			continue
		}

		var rows int
		// table names come from schema/*.sql and match \w+, so they are safe to put into the query
		if err = db.QueryRow("SELECT COUNT(*) FROM " + table).Scan(&rows); err != nil {
			t.Errorf("count rows of %s: %v", table, err)
			continue
		}
		if rows != expectedRows[table] {
			t.Errorf("table %s has %d rows, expected %d (INSERT statements in schema/*.sql)", table, rows, expectedRows[table])
		}
	}
}

func requireDocker(t *testing.T) {
	t.Helper()
	if err := exec.Command("docker", "info").Run(); err != nil {
		if os.Getenv("CI") != "" {
			t.Fatalf("docker is required to test the image: %v", err)
		}
		t.Skipf("docker is not available: %v", err)
	}
}

// readBuildContext lists the directories of the build context. Docker reads its files and the
// test does not, so `go test`, which reruns a cached test only when a file the test read changed,
// would not see them; a listed directory makes it compare the files in it.
func readBuildContext(t *testing.T) {
	t.Helper()
	if err := filepath.WalkDir(".", func(_ string, _ fs.DirEntry, err error) error { return err }); err != nil {
		t.Fatalf("read the build context: %v", err)
	}
}

// docker runs a docker command and returns its trimmed stdout.
func docker(t *testing.T, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	cmd := exec.Command("docker", args...)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		t.Fatalf("docker %s: %v\nstdout:\n%s\nstderr:\n%s", args[0], err, stdout.String(), stderr.String())
	}
	return strings.TrimSpace(stdout.String())
}

// waitForHealth waits until the container health status is "healthy" or "unhealthy" and returns it.
func waitForHealth(t *testing.T, container string) string {
	t.Helper()
	deadline := time.Now().Add(healthTimeout)
	status := ""
	for time.Now().Before(deadline) {
		status = docker(t, "inspect", "--format", "{{.State.Health.Status}}", container)
		if status == "healthy" || status == "unhealthy" {
			return status
		}
		time.Sleep(500 * time.Millisecond)
	}
	return status
}

func userTables(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()
	rows, err := db.Query("SELECT TRIM(RDB$RELATION_NAME) FROM RDB$RELATIONS WHERE RDB$SYSTEM_FLAG = 0 AND RDB$VIEW_BLR IS NULL")
	if err != nil {
		t.Fatalf("list tables: %v", err)
	}
	defer rows.Close()

	tables := make(map[string]bool)
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			t.Fatalf("scan table name: %v", err)
		}
		tables[name] = true
	}
	if err = rows.Err(); err != nil {
		t.Fatalf("list tables: %v", err)
	}
	return tables
}

// parseSchema returns the tables created by schema/*.sql and the number of rows inserted into each of them.
func parseSchema(t *testing.T) (tables []string, rows map[string]int) {
	t.Helper()
	files, err := filepath.Glob("schema/*.sql")
	if err != nil {
		t.Fatalf("list schema files: %v", err)
	}

	rows = make(map[string]int)
	for _, file := range files {
		content, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read %s: %v", file, err)
		}
		for _, match := range createTableRegexp.FindAllSubmatch(content, -1) {
			tables = append(tables, strings.ToUpper(string(match[1])))
		}
		for _, match := range insertIntoRegexp.FindAllSubmatch(content, -1) {
			rows[strings.ToUpper(string(match[1]))]++
		}
	}
	return tables, rows
}
