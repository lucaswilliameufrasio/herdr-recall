package server

import (
	"crypto/tls"
	"errors"
	"os"
)

// ValidateListenerCert checks the pair before the process listens.
// The error is a fixed sentence and does not include the key or the path.
func ValidateListenerCert(certPath, keyPath string) error {
	if certPath == "" || keyPath == "" {
		return errors.New("TLS exige certificado")
	}
	keyInfo, err := os.Lstat(keyPath)
	if err != nil || keyInfo.Mode()&os.ModeSymlink != 0 || !keyInfo.Mode().IsRegular() {
		return errors.New("chave TLS inválida")
	}
	if keyInfo.Mode().Perm()&0o077 != 0 {
		return errors.New("chave TLS não é privada")
	}
	certInfo, err := os.Lstat(certPath)
	if err != nil || certInfo.Mode()&os.ModeSymlink != 0 || !certInfo.Mode().IsRegular() {
		return errors.New("certificado TLS inválido")
	}
	if _, err := tls.LoadX509KeyPair(certPath, keyPath); err != nil {
		return errors.New("certificado TLS inválido")
	}
	return nil
}
