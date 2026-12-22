package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"time"
)

// SigninCodeTTL is how long a sign-in code can be redeemed after it is created.
const SigninCodeTTL = 10 * time.Minute

// ErrInvalidSigninCode is returned for a code that is unknown, expired or
// already redeemed.
var ErrInvalidSigninCode = errors.New("invalid sign-in code")

// CreateSigninCode returns a new single-use sign-in code and removes expired
// ones. Only the code's hash is stored, in the database rather than in memory,
// so a code created by one process can be redeemed by another.
func (m *Manager) CreateSigninCode(ctx context.Context) (string, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", fmt.Errorf("read random: %w", err)
	}
	code := base64.RawURLEncoding.EncodeToString(raw)

	now := time.Now().UTC()
	if _, err := m.DB.ExecContext(ctx,
		`DELETE FROM ui_signin_codes WHERE expires_at <= ?`, now.Unix(),
	); err != nil {
		return "", fmt.Errorf("clear expired sign-in codes: %w", err)
	}
	if _, err := m.DB.ExecContext(ctx,
		`INSERT INTO ui_signin_codes(code_hash, expires_at, created_at) VALUES(?, ?, ?)`,
		hashToken(code), now.Add(SigninCodeTTL).Unix(), now.Format(time.RFC3339),
	); err != nil {
		return "", fmt.Errorf("insert sign-in code: %w", err)
	}
	return code, nil
}

// RedeemSigninCode consumes code. It returns nil for exactly one caller per
// unexpired code and ErrInvalidSigninCode otherwise.
func (m *Manager) RedeemSigninCode(ctx context.Context, code string) error {
	// Checking and consuming in one statement keeps concurrent redeems of the
	// same code from both succeeding.
	res, err := m.DB.ExecContext(ctx,
		`DELETE FROM ui_signin_codes WHERE code_hash = ? AND expires_at > ?`,
		hashToken(code), time.Now().Unix(),
	)
	if err != nil {
		return fmt.Errorf("redeem sign-in code: %w", err)
	}
	n, err := res.RowsAffected()
	if err != nil {
		return fmt.Errorf("redeem sign-in code: %w", err)
	}
	if n != 1 {
		return ErrInvalidSigninCode
	}
	return nil
}
