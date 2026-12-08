package filestorage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
)

type Interface interface {
	Get() ([]byte, error)
	Set(value []byte) error
}

type Storage struct {
	File  string
	value []byte
}

func (storage *Storage) Get() ([]byte, error) {
	if storage.value == nil {
		_, err := os.Stat(storage.File)
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}

		storage.value, err = os.ReadFile(storage.File)
		if err != nil {
			return nil, err
		}
	}

	return storage.value, nil
}

func (storage *Storage) Set(value []byte) error {
	if bytes.Equal(storage.value, value) {
		return nil
	}

	err := writeFileAtomically(storage.File, value)
	if err != nil {
		return err
	}

	storage.value = value
	return nil
}

// writeFileAtomically replaces name with data, or leaves it as it was: data goes to a new file in the
// same directory, which then takes the place of name. A process killed in the middle, or a full disk,
// leaves the old state whole instead of a truncated file, which the importers would read as their state.
func writeFileAtomically(name string, data []byte) (err error) {
	tmp, err := os.CreateTemp(filepath.Dir(name), filepath.Base(name)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.Remove(tmp.Name())
		}
	}()

	_, err = tmp.Write(data)
	if err == nil {
		err = tmp.Sync()
	}
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err == nil {
		// CreateTemp makes the file 0600; keep the mode os.WriteFile gave the state files
		err = os.Chmod(tmp.Name(), 0644)
	}
	if err == nil {
		err = os.Rename(tmp.Name(), name)
	}
	return err
}
