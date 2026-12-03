//go:build !darwin || !cgo

package session

type systemVault struct{}

func (systemVault) read(string) ([]byte, error) { return nil, nil }
func (systemVault) write(string, []byte) error  { return errVault }
