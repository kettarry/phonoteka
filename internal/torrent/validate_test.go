package torrent

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"
)

func TestValidate(t *testing.T) {
	v1 := []byte("d4:infod6:lengthi1e4:name1:x12:piece lengthi1e6:pieces20:01234567890123456789ee")
	v2 := []byte("d4:infod9:file treed1:xd0:d6:lengthi1e11:pieces root32:01234567890123456789012345678901eee12:meta versioni2e4:name1:x12:piece lengthi16384eee")
	for _, data := range [][]byte{v1, v2} {
		if err := Validate(data); err != nil {
			t.Fatal(err)
		}
	}
	for _, data := range [][]byte{[]byte("d4:infodee"), []byte("<html>login"), []byte("magnet:?xt=x"), bytes.Replace(v1, []byte("i1e"), []byte("i0e"), 1), append(bytes.Clone(v1), 'x'), bytes.Replace(v2, []byte("6:lengthi1e"), []byte("6:lengthi-1e"), 1), bytes.Replace(v2, []byte("11:pieces root32:01234567890123456789012345678901"), nil, 1),
		bytes.Replace(v2, []byte("i16384e"), []byte("i8192e"), 1),
		bytes.Replace(v2, []byte("i16384e"), []byte("i17000e"), 1), bytes.Repeat([]byte("x"), MaxSize+1)} {
		if Validate(data) == nil {
			t.Fatalf("invalid metainfo accepted (%d bytes)", len(data))
		}
	}
}

func TestMultiPieceV2(t *testing.T) {
	layer := bytes.Repeat([]byte("a"), 64)
	root := sha256.Sum256(layer)
	meta := []byte(fmt.Sprintf("d4:infod9:file treed1:xd0:d6:lengthi32768e11:pieces root32:%seee12:meta versioni2e4:name1:x12:piece lengthi16384ee12:piece layersd32:%s64:%see", root[:], root[:], layer))
	if err := Validate(meta); err != nil {
		t.Fatal(err)
	}
	meta[len(meta)-3] ^= 1
	if Validate(meta) == nil {
		t.Fatal("damaged piece layer accepted")
	}
}
