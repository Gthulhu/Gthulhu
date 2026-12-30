// SPDX-FileCopyrightText: 2025 Gthulhu Team
//
// SPDX-License-Identifier: Apache-2.0

package client

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// TokenStorage represents the stored token information.
type TokenStorage struct {
	// Server is the API server that issued the tokens. They are sent nowhere else.
	Server       string `json:"server"`
	Token        string `json:"token"`
	RefreshToken string `json:"refresh_token,omitempty"`
	// ExpiresAt is the expiry of Token, not of RefreshToken.
	ExpiresAt time.Time `json:"expires_at"`
}

// tokenDir is a variable so that tests can redirect it.
var tokenDir = "/tmp"

// getTokenFilePath returns the path to the token storage file.
func getTokenFilePath() (string, error) {
	// Use /tmp for temporary token storage (auto-cleared on reboot)
	// Include user ID to avoid conflicts in multi-user systems
	userID := os.Getuid()
	tokenFile := filepath.Join(tokenDir, fmt.Sprintf("gthulhu-token-%d.json", userID))

	return tokenFile, nil
}

// SaveToken persists the tokens to disk. It replaces the file atomically, so
// concurrent CLI processes never read a partial file and the tokens are never
// written into a file that someone else created.
func SaveToken(storage *TokenStorage) error {
	tokenFile, err := getTokenFilePath()
	if err != nil {
		return err
	}

	data, err := json.MarshalIndent(storage, "", "  ")
	if err != nil {
		return fmt.Errorf("marshal token: %w", err)
	}

	// CreateTemp creates the file with mode 0600.
	tmp, err := os.CreateTemp(filepath.Dir(tokenFile), filepath.Base(tokenFile)+".*")
	if err != nil {
		return fmt.Errorf("create token file: %w", err)
	}
	defer os.Remove(tmp.Name()) // no-op once renamed
	_, writeErr := tmp.Write(data)
	if err := errors.Join(writeErr, tmp.Close()); err != nil {
		return fmt.Errorf("write token file: %w", err)
	}
	if err := os.Rename(tmp.Name(), tokenFile); err != nil {
		return fmt.Errorf("replace token file: %w", err)
	}

	return nil
}

// LoadToken returns the tokens stored for server, or nil if there are none. The
// access token may be expired; the refresh token can then renew it.
func LoadToken(server string) (*TokenStorage, error) {
	tokenFile, err := getTokenFilePath()
	if err != nil {
		return nil, err
	}

	data, err := os.ReadFile(tokenFile)
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil // No token stored yet
		}
		return nil, fmt.Errorf("read token file: %w", err)
	}

	var storage TokenStorage
	if err := json.Unmarshal(data, &storage); err != nil {
		return nil, fmt.Errorf("unmarshal token: %w", err)
	}
	if storage.Server != server {
		return nil, nil
	}

	return &storage, nil
}

// ClearToken removes the stored token.
func ClearToken() error {
	tokenFile, err := getTokenFilePath()
	if err != nil {
		return err
	}

	if err := os.Remove(tokenFile); err != nil && !os.IsNotExist(err) {
		return fmt.Errorf("remove token file: %w", err)
	}

	return nil
}
