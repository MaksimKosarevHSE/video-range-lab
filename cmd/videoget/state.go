package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

type partialState struct {
	URL  string
	ETag string
	Size int64
}

func loadState(path string) (partialState, error) {
	var state partialState
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	if err := json.Unmarshal(data, &state); err != nil {
		return partialState{}, nil
	}
	return state, nil
}

func saveState(path string, state partialState) error {
	temp, err := os.CreateTemp(filepath.Dir(path), ".videoget-state-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	err = json.NewEncoder(temp).Encode(state)
	if err == nil {
		err = temp.Sync()
	}
	if err := errors.Join(err, temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), path)
}

func hashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s должен быть обычным файлом", path)
	}
	digest := sha256.New()
	if _, err := io.Copy(digest, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(digest.Sum(nil)), nil
}

func publish(partPath, output, sum string) error {
	// Готовый файл появляется сразу и не перезаписывает существующий.
	if err := os.Link(partPath, output); err != nil {
		return err
	}
	if err := os.Remove(partPath); err != nil {
		return err
	}
	if err := os.Remove(partPath + ".json"); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	fmt.Printf("Готово %s\nSHA-256 %s (совпал)\n", output, sum)
	return nil
}
