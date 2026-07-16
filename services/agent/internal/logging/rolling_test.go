package logging

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRollingWriterRotatesAndKeepsBackups(t *testing.T) {
	path := filepath.Join(t.TempDir(), "agent.log")
	writer, err := Open(path, 12, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{"first-line\n", "second-line\n", "third-line\n"} {
		if _, err := writer.Write([]byte(line)); err != nil {
			t.Fatal(err)
		}
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}

	assertFileContains(t, path, "third-line")
	assertFileContains(t, path+".1", "second-line")
	assertFileContains(t, path+".2", "first-line")
}

func assertFileContains(t *testing.T, path, expected string) {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(content), expected) {
		t.Fatalf("%s does not contain %q", path, expected)
	}
}
