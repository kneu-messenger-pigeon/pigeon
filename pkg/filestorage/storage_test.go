package filestorage

import (
	"github.com/stretchr/testify/assert"
	"os"
	"path/filepath"
	"testing"
)

func TestStorageGet(t *testing.T) {
	filename := "storage-read-test.txt"
	expected := []byte("read-value-from-storage")

	err := os.WriteFile(filename, expected, 0644)
	defer os.Remove(filename)
	assert.NoErrorf(t, err, `Failed to write test file "%s" %s`, filename, err)

	storage := Storage{
		File: filename,
	}

	actual, err := storage.Get()
	assert.NoErrorf(t, err, `storage.Get("") failed: file to read storage file: %s`, err)
	assert.Equalf(t, expected, actual, "Expected %s, actual data in file: %s", expected, actual)
}

func TestStorageGetNotExistsFile(t *testing.T) {
	filename := "storage-not-exists.txt"
	if _, err := os.Stat(filename); err == nil {
		err = os.Remove(filename)
		t.Fatalf(`Failed to remove file "%s" %s`, filename, err)
	}

	storage := Storage{
		File: filename,
	}
	actualString, err := storage.Get()
	assert.NoErrorf(t, err, `storage.Get("") failed: file to read storage file: %s`, err)
	assert.Emptyf(t, actualString, `storage.Get("") = %q, want match for empty string`, actualString)
}

func TestStorageSet(t *testing.T) {
	filename := "storage-Set-test.txt"
	expected := []byte("Set-value-to-storage")

	storage := Storage{
		File: filename,
	}

	defer os.Remove(filename)

	for i := 1; i < 3; i++ {
		err := storage.Set(expected)

		assert.NoErrorf(t, err, `storage.Set("") failed: %v`, err)
		assert.FileExists(t, filename, `Storage file not exists after execute storage.Set("")`)

		actualData, err := os.ReadFile(filename)
		assert.NoErrorf(t, err, `storage.Set("") failed: file to read storage file: %s`, err)
		assert.Equalf(t, expected, actualData, "Data in file is not match with excpected value: %s != %s", expected, actualData)
	}
}

func TestStorageGetSet(t *testing.T) {
	filename := "storage-Get-Set-test.txt"
	expected := []byte("Set-value-to-Get-from-storage")

	storage := Storage{
		File: filename,
	}

	err := storage.Set(expected)
	defer os.Remove(filename)
	assert.NoErrorf(t, err, `storage.Set("") failed: %v`, err)

	// re init Storage for reset cache
	storage = Storage{
		File: filename,
	}

	actual, err := storage.Get()
	assert.NoErrorf(t, err, `storage.Get("") failed: file to read storage file: %s`, err)
	assert.Equalf(
		t, expected, actual,
		"Expected %s, actual data in file: %s",
		expected, actual,
	)
}

func TestStorageSetWithWrongPath(t *testing.T) {
	filename := "not-exists-dir/not-exist/random\n&@random.txt"
	expected := []byte("Set-value-to-storage")

	storage := Storage{
		File: filename,
	}

	err := storage.Set(expected)

	assert.Errorf(t, err, `storage.Set("") not failed`)
	var PathError *os.PathError
	assert.ErrorAs(t, err, &PathError, "Expect for fs.PathError, got %v", err)
}

func TestStorageGetWithWrongPath(t *testing.T) {
	storage := Storage{
		File: os.TempDir(),
	}

	value, err := storage.Get()

	assert.Errorf(t, err, `storage.Set("") not failed`)
	var PathError *os.PathError
	assert.ErrorAs(t, err, &PathError, "Expect for fs.PathError, got %v", err)
	assert.Emptyf(t, value, "Not empty value: %s", value)
}

func TestStorageSetKeepsOldFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	// a directory in the place of the file: the new file cannot be renamed over it
	filename := filepath.Join(dir, "state.bin")
	assert.NoError(t, os.Mkdir(filename, 0755))

	storage := Storage{File: filename}
	err := storage.Set([]byte("new-value"))
	assert.Error(t, err)

	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	assert.Len(t, entries, 1, "the temporary file is removed after a failure")
	assert.True(t, entries[0].IsDir())
}

func TestStorageSetReplacesFile(t *testing.T) {
	dir := t.TempDir()
	filename := filepath.Join(dir, "state.bin")
	assert.NoError(t, os.WriteFile(filename, []byte("a longer old value"), 0644))

	storage := Storage{File: filename}
	assert.NoError(t, storage.Set([]byte("new")))

	actual, err := os.ReadFile(filename)
	assert.NoError(t, err)
	assert.Equal(t, []byte("new"), actual)

	info, err := os.Stat(filename)
	assert.NoError(t, err)
	assert.Equal(t, os.FileMode(0644), info.Mode().Perm())

	entries, err := os.ReadDir(dir)
	assert.NoError(t, err)
	assert.Len(t, entries, 1, "no temporary file is left behind")
}
