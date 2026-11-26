//go:build !windows

package studio

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
	"os"
	"path/filepath"
)

func (s *Studio) sealSecret(id string, data []byte) ([]byte, error) {
	aead, err := s.secretCipher(true)
	if err != nil {
		return nil, err
	}
	return aead.Seal(nil, nil, data, []byte(id)), nil
}

func (s *Studio) openSecret(id string, data []byte) ([]byte, error) {
	aead, err := s.secretCipher(false)
	if err != nil {
		return nil, err
	}
	return aead.Open(nil, nil, data, []byte(id))
}

func (s *Studio) secretCipher(create bool) (cipher.AEAD, error) {
	// Credential writes are serialized by the database transaction.
	path := filepath.Join(s.root, "data", "credential.key")
	key, err := os.ReadFile(path)
	if os.IsNotExist(err) && create {
		key = make([]byte, 32)
		rand.Read(key)
		file, openErr := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return nil, openErr
		}
		_, err = file.Write(key)
		err = errors.Join(err, file.Sync(), file.Close())
		if err != nil {
			_ = os.Remove(path)
		}
	}
	defer clear(key)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCMWithRandomNonce(block)
}
