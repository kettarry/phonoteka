//go:build darwin && cgo

package session

/*
#cgo LDFLAGS: -framework Foundation -framework Security
#include <stdlib.h>
int sessionRead(const char *account, void **out, int *length);
int sessionWrite(const char *account, const void *value, int length);
*/
import "C"
import "unsafe"

type systemVault struct{}

func (systemVault) read(account string) ([]byte, error) {
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	var buf unsafe.Pointer
	var length C.int
	if C.sessionRead(key, &buf, &length) != 0 {
		return nil, errVault
	}
	defer C.free(buf)
	return C.GoBytes(buf, length), nil
}
func (systemVault) write(account string, data []byte) error {
	key := C.CString(account)
	defer C.free(unsafe.Pointer(key))
	if C.sessionWrite(key, unsafe.Pointer(unsafe.SliceData(data)), C.int(len(data))) != 0 {
		return errVault
	}
	return nil
}
