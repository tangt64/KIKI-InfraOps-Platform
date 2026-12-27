package main

import (
	"errors"
	"io"
	"os"
	"strings"
	"time"
)

// Bootstrap only a fresh account store. The password never appears in argv.
func (a *accounts) bootstrapAdmin(in io.Reader) error {
	user := os.Getenv("PLATFORM_ADMIN_USERS")
	data, err := io.ReadAll(io.LimitReader(in, 1025))
	password := strings.TrimRight(string(data), "\r\n")
	if err != nil || len(data) > 1024 || len(password) < 16 || !inventoryName.MatchString(user) || strings.ContainsAny(password, "\r\n") {
		return errors.New("set one PLATFORM_ADMIN_USERS login and supply a 16-1024 byte password on stdin")
	}
	hash, err := passwordHash(password)
	if err != nil {
		return err
	}
	result, err := a.db.Exec("INSERT INTO users(username,password_hash,created_at) SELECT ?,?,? WHERE NOT EXISTS(SELECT 1 FROM users)", user, hash, timestamp(time.Now()))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil || n != 1 {
		return errors.New("account store not empty")
	}
	return nil
}
