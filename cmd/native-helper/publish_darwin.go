package main

/*
#include <stdio.h>
*/
import "C"

import (
	"syscall"
	"unsafe"
)

// Ask Darwin to publish only while the name is free. The caller handles
// filesystems such as exFAT whose drivers return ENOTSUP for RENAME_EXCL.
func publishNew(staged, destination string) error {
	old, err := syscall.BytePtrFromString(staged)
	if err != nil {
		return err
	}
	newPath, err := syscall.BytePtrFromString(destination)
	if err != nil {
		return err
	}
	rc, err := C.renamex_np((*C.char)(unsafe.Pointer(old)), (*C.char)(unsafe.Pointer(newPath)), C.RENAME_EXCL)
	if rc != 0 {
		return err
	}
	return nil
}
