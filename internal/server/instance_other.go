//go:build !linux && !darwin

package server

import (
	"errors"
	"os"
)

func acquireInstance(string) (*os.File, error) {
	return nil, errors.New("plataforma sem suporte ao bloqueio")
}

func releaseInstance(*os.File) {}
