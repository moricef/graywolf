package webapi

import (
	"errors"
	"fmt"
	"io"
	"os"

	"filippo.io/age"
)

// Protected backups are standard age files (age-encryption.org/v1) with a
// passphrase, so the age command line tool can also open them.
const (
	ageHeader            = "age-encryption.org/v1\n"
	minBackupPassword    = 8
	encryptedBackupExt   = ".age"
	errPasswordNeeded    = "this backup is protected: enter its password"
	errPasswordIncorrect = "wrong backup password"
)

func encryptBackup(src, dst, password string) error {
	recipient, err := age.NewScryptRecipient(password)
	if err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w, err := age.Encrypt(out, recipient)
	if err == nil {
		if _, err = io.Copy(w, in); err == nil {
			err = w.Close()
		}
	}
	return errors.Join(err, out.Close())
}

// decryptBackup writes the decrypted backup to a new file in dir. Nothing is
// kept unless the whole file is authentic.
func decryptBackup(src, dir, password string) (string, error) {
	if password == "" {
		return "", errors.New(errPasswordNeeded)
	}
	identity, err := age.NewScryptIdentity(password)
	if err != nil {
		return "", err
	}
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	r, err := age.Decrypt(in, identity)
	if err != nil {
		var noMatch *age.NoIdentityMatchError
		if errors.As(err, &noMatch) {
			return "", errors.New(errPasswordIncorrect)
		}
		return "", fmt.Errorf("unreadable protected backup: %w", err)
	}
	out, err := os.CreateTemp(dir, ".graywolf-decrypted-*")
	if err != nil {
		return "", err
	}
	n, err := io.Copy(out, io.LimitReader(r, maxRestoreBytes+1))
	if err == nil && n > maxRestoreBytes {
		err = errors.New("backup exceeds maximum allowed size")
	}
	if err = errors.Join(err, out.Close()); err != nil {
		_ = os.Remove(out.Name())
		return "", fmt.Errorf("damaged protected backup: %w", err)
	}
	return out.Name(), nil
}
